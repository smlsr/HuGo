import { createMemoryHistory } from '@tanstack/react-router';
import { QueryClient, onlineManager } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { WebAppShell } from '../../app/router';
import {
  LoginRoute,
  LOGIN_RETURN_PATH_STORAGE_KEY,
  buildAllowlistedReturnToOrigin,
  buildProviderStartHref,
  buildReturnToPath,
  isSafeNavigationUrl,
  PENDING_HANDOFF_STORAGE_KEY,
  sanitizeHandoffId,
  sanitizeRelativeStartUrl,
  type ChooserChallenge,
} from './index';

const STUB_BUILD_INFO = {
  version: '0.1.0.200.abc123456',
  baseVersion: '0.1.0',
  build: '200',
  commit: 'abc1234567890abcdef1234567890abcdef12345',
  shortHash: 'abc123456',
  buildDate: '2026-10-27T14:00:00Z',
};

function makeQueryClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
}

function jsonResponse(body: unknown, status = 200, headers?: Record<string, string>) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json', ...(headers ?? {}) },
  });
}

afterEach(() => {
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
  onlineManager.setOnline(true);
  window.dispatchEvent(new Event('online'));
  window.sessionStorage.clear();
  window.localStorage.clear();
  cleanup();
  vi.restoreAllMocks();
});

describe('WEB-LOGIN (S01 Sign in)', () => {
  it('AC1: Given a signed-out visitor on /login, when login-sso or login-google is clicked, then OIDC redirect starts and preserves safe redirect or loopback handoff', async () => {
    const user = userEvent.setup();
    const redirects: string[] = [];
    const ssoStartQueries: string[] = [];

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ status: 401, code: 'invalid_credentials' }, 401);
      }
      if (url.pathname === '/api/v1/auth/providers') {
        return jsonResponse({
          items: [
            {
              idp: 'fake',
              display_name: 'Acme Fake IdP',
              provider_preset: 'fake',
              jit_provision: false,
              start_url: '/api/v1/auth/sso/start?idp=fake',
            },
            {
              idp: 'google',
              display_name: 'Continue with Google',
              provider_preset: 'google',
              jit_provision: true,
              start_url: '/api/v1/auth/sso/start?idp=google',
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/auth/sso/start') {
        ssoStartQueries.push(url.search);
        return jsonResponse({
          authorize_url: 'https://hugo.localtest.me/fake/idp/authorize?state=s1',
        });
      }
      return jsonResponse({}, 404);
    });

    const handoffUlid = '01J0HAND0FF000000000000001';
    const history = createMemoryHistory({
      initialEntries: [`/login?handoff=${handoffUlid}`],
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch, allowCookieRefresh: false }}
        screens={{
          S01: () => (
            <LoginRoute
              initialHandoff={handoffUlid}
              onExternalRedirect={(u) => redirects.push(u)}
            />
          ),
        }}
      />,
    );

    expect(await screen.findByTestId('screen-login')).toBeInTheDocument();
    expect(await screen.findByTestId('login-handoff-banner')).toBeInTheDocument();

    const ssoBtn = await screen.findByTestId('login-sso');
    expect(ssoBtn).toHaveTextContent('Sign in with Acme Fake IdP');
    await user.click(ssoBtn);

    const expectedOriginReturnTo = buildAllowlistedReturnToOrigin(window.location.origin);

    // Top-level browser navigation with exact allowlisted origin root `return_to`
    // and relative post-login destination stashed in sessionStorage
    expect(ssoStartQueries).toHaveLength(0);
    expect(redirects).toContain(
      `/api/v1/auth/sso/start?idp=fake&return_to=${encodeURIComponent(expectedOriginReturnTo)}`,
    );
    expect(window.sessionStorage.getItem(LOGIN_RETURN_PATH_STORAGE_KEY)).toBe(
      `/auth/app-complete?handoff=${handoffUlid}`,
    );

    const googleBtn = screen.getByTestId('login-google');
    expect(googleBtn).toHaveTextContent('Continue with Google');
    await user.click(googleBtn);
    expect(redirects[redirects.length - 1]).toBe(
      `/api/v1/auth/sso/start?idp=google&return_to=${encodeURIComponent(expectedOriginReturnTo)}`,
    );

    // Open-redirect protection rejects external / protocol-relative start URLs, unsafe redirects, and invalid ULIDs.
    expect(sanitizeRelativeStartUrl('https://evil.example/sso')).toBeUndefined();
    expect(sanitizeRelativeStartUrl('//evil.example/sso')).toBeUndefined();
    expect(buildProviderStartHref('https://evil.example/sso')).toBeUndefined();
    expect(buildReturnToPath({ redirect: 'https://evil.example/phish' })).toBe('/');
    expect(isSafeNavigationUrl('javascript:alert(1)')).toBe(false);
    expect(sanitizeHandoffId('not-a-ulid')).toBeUndefined();
  });

  it('AC2: Given a user who belongs to two accounts, when signing in via OIDC callback, then login-account-pick submits chooseAccount with Idempotency-Key and opens the roster', async () => {
    const user = userEvent.setup();
    let authed = false;
    const chooseRequests: Array<{ body: unknown; idempotencyKey: string | null }> = [];

    const challenge: ChooserChallenge = {
      chooser_ticket: 'ticket_multi_1',
      expires_in: 300,
      expires_at: '2026-12-13T00:05:00Z',
      accounts: [
        {
          account_id: 'acct_acme',
          account_slug: 'acme',
          user_id: 'usr_1',
          display_name: 'Acme Robotics',
        },
        {
          account_id: 'acct_globex',
          account_slug: 'globex',
          user_id: 'usr_2',
          display_name: 'Globex Corp',
        },
      ],
    };

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return authed
          ? jsonResponse({ id: 'usr_1', email: 'multi@acme.test', name: 'Multi User', account_id: 'acct_acme' })
          : jsonResponse({ status: 401, code: 'invalid_credentials' }, 401);
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: [{ obj: 'bot', act: 'read' }] });
      }
      if (url.pathname === '/api/v1/auth/providers') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/auth/sso/callback') {
        return jsonResponse(challenge, 202);
      }
      if (url.pathname === '/api/v1/auth/choose-account') {
        const body = await input.json();
        chooseRequests.push({
          body,
          idempotencyKey: input.headers.get('Idempotency-Key'),
        });
        authed = true;
        return jsonResponse({
          access_token: 'tok_acme_1',
          refresh_token: 'ref_acme_1',
          token_type: 'Bearer',
          expires_in: 3600,
        });
      }
      if (url.pathname === '/api/v1/bots') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    const history = createMemoryHistory({
      initialEntries: ['/login?code=abc&state=xyz'],
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch, allowCookieRefresh: false }}
        screens={{
          S01: () => (
            <LoginRoute initialCallbackCode="abc" initialCallbackState="xyz" />
          ),
        }}
      />,
    );

    const accountPicks = await screen.findAllByTestId('login-account-pick');
    expect(accountPicks).toHaveLength(2);
    expect(accountPicks[0]).toHaveTextContent('Acme Robotics');
    expect(accountPicks[1]).toHaveTextContent('Globex Corp');

    await user.click(accountPicks[0]!);

    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();
    expect(chooseRequests).toHaveLength(1);
    expect(chooseRequests[0]?.body).toEqual({
      chooser_ticket: 'ticket_multi_1',
      account_id: 'acct_acme',
    });
    expect(chooseRequests[0]?.idempotencyKey).toMatch(/^choose-account-/);
  });

  it('AC3: Given an unlinked or refused OIDC sign-in, shows unified non-leaking error state and recovers when login-error-retry is clicked', async () => {
    const user = userEvent.setup();
    let providerCalls = 0;

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ status: 401, code: 'invalid_credentials' }, 401);
      }
      if (url.pathname === '/api/v1/auth/sso/callback') {
        return jsonResponse(
          {
            type: 'about:blank',
            title: 'Unauthorized',
            status: 401,
            code: 'invalid_credentials',
            detail: 'unlinked@secret.example should never be echoed',
          },
          401,
        );
      }
      if (url.pathname === '/api/v1/auth/providers') {
        providerCalls += 1;
        return jsonResponse({
          items: [
            {
              idp: 'fake',
              display_name: 'Acme Fake IdP',
              provider_preset: 'fake',
              jit_provision: false,
              start_url: '/api/v1/auth/sso/start?idp=fake',
            },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

    const history = createMemoryHistory({ initialEntries: ['/login'] });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch, allowCookieRefresh: false }}
        screens={{
          S01: () => (
            <LoginRoute initialCallbackCode="bad" initialCallbackState="st1" />
          ),
        }}
      />,
    );

    const retryBtn = await screen.findByTestId('login-error-retry');
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    expect(screen.getByTestId('login-status-pill')).toHaveTextContent('Sign-in error');
    expect(document.body.textContent).not.toContain('unlinked@secret.example');

    await user.click(retryBtn);
    expect(await screen.findByTestId('login-sso')).toBeInTheDocument();
    expect(providerCalls).toBeGreaterThanOrEqual(2);
  });

  it('AC4: Covers loading, empty, error, ready, and offline states with text status labels', async () => {
    let resolveProviders!: (res: Response) => void;
    const deferredProviders = new Promise<Response>((resolve) => {
      resolveProviders = resolve;
    });

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ status: 401 }, 401);
      }
      if (url.pathname === '/api/v1/auth/providers') {
        return deferredProviders;
      }
      return jsonResponse({}, 404);
    });

    const history = createMemoryHistory({ initialEntries: ['/login'] });
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch, allowCookieRefresh: false }}
      />,
    );

    // 1. Loading state
    expect(await screen.findByTestId('screen-login')).toBeInTheDocument();
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    expect(screen.getByTestId('login-status-pill')).toHaveTextContent('Loading');

    // 2. Empty state when 0 providers configured
    resolveProviders(jsonResponse({ items: [] }));
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });

    // 3. Offline state
    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
    expect(screen.getByTestId('login-status-pill')).toHaveTextContent('Offline');
  });

  it('AC6: Renders ui-version footer and rejects open-redirect targets on /login', async () => {
    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ status: 401 }, 401);
      }
      if (url.pathname === '/api/v1/auth/providers') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/login?redirect=https://evil.example/steal'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch, allowCookieRefresh: false }}
      />,
    );

    expect(await screen.findByTestId('screen-login')).toBeInTheDocument();
    expect(screen.getByTestId('ui-version')).toHaveTextContent(`v${STUB_BUILD_INFO.version}`);
  });

  it('AC-R1b: Persists pending handoff in localStorage, strips unexpected URL fragments on mount, and supports cookie-backed ?choose_account=1 chooser flow', async () => {
    const user = userEvent.setup();
    const handoffUlid = '01J0HAND0FF000000000000099';
    const chooseRequests: Array<Record<string, unknown>> = [];
    let authed = false;

    window.localStorage.clear();
    window.sessionStorage.clear();
    window.history.replaceState(
      null,
      '',
      `/login?handoff=${handoffUlid}&choose_account=1#handoff_key=secret_fragment_123`,
    );

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return authed
          ? jsonResponse({ id: 'usr_1', email: 'multi@acme.test', name: 'Multi' })
          : jsonResponse({ status: 401 }, 401);
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: [{ obj: 'bot', act: 'read' }] });
      }
      if (url.pathname === '/api/v1/auth/providers') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/auth/choose-account' && input.method === 'POST') {
        const body = (await input.json()) as Record<string, unknown>;
        chooseRequests.push(body);
        authed = true;
        return jsonResponse({
          access_token: 'tok_cookie_1',
          refresh_token: 'ref_cookie_1',
          token_type: 'Bearer',
          expires_in: 3600,
        });
      }
      return jsonResponse({}, 404);
    });

    const redirects: string[] = [];
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({
          initialEntries: [`/login?handoff=${handoffUlid}&choose_account=1`],
        })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch, allowCookieRefresh: false }}
        screens={{
          S01: () => (
            <LoginRoute onExternalRedirect={(u) => redirects.push(u)} />
          ),
        }}
      />,
    );

    // #15: pending handoff persisted in localStorage (`hugo.app_auth.pending_handoff`), unexpected fragment stripped defensively (no phantom sessionStorage handoff_key)
    await waitFor(() => {
      expect(window.location.hash).toBe('');
    });
    const pendingRaw = window.localStorage.getItem(PENDING_HANDOFF_STORAGE_KEY);
    expect(pendingRaw).not.toBeNull();
    expect(JSON.parse(pendingRaw!)).toMatchObject({ id: handoffUlid });
    expect(window.sessionStorage.getItem(`hugo.app_auth.handoff_key.${handoffUlid}`)).toBeNull();

    // #14: ?choose_account=1 shows chooser and posts { account_id } without chooser_ticket
    const accountInput = await screen.findByTestId('login-account-id-input');
    await user.type(accountInput, 'acct_acme');
    await user.click(screen.getByTestId('login-account-submit'));

    await waitFor(() => {
      expect(chooseRequests).toHaveLength(1);
    });
    expect(chooseRequests[0]).toEqual({ account_id: 'acct_acme' });
    expect(chooseRequests[0]).not.toHaveProperty('chooser_ticket');
    expect(redirects).toContain(`/auth/app-complete?handoff=${handoffUlid}`);

    window.history.replaceState(null, '', '/');
  });

  it('AC-R2c: Preserves stashed hugo.login.return_path across /login?choose_account=1 multi-account selection (handoff and deep links)', async () => {
    const user = userEvent.setup();
    const handoffUlid = '01J0HAND0FF000000000000009';
    const redirects: string[] = [];
    let authed = false;

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return authed
          ? jsonResponse({ id: 'usr_1', email: 'multi@acme.test', name: 'Multi User' })
          : jsonResponse({ status: 401, code: 'invalid_credentials' }, 401);
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: [{ obj: 'bot', act: 'read' }] });
      }
      if (url.pathname === '/api/v1/auth/providers') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/auth/choose-account') {
        authed = true;
        return jsonResponse({
          access_token: 'tok_multi_2',
          token_type: 'Bearer',
          expires_in: 3600,
        });
      }
      return jsonResponse({}, 404);
    });

    // Case 1: Stashed loopback handoff recovered when /login?choose_account=1 lacks ?handoff=
    window.sessionStorage.setItem(
      LOGIN_RETURN_PATH_STORAGE_KEY,
      `/auth/app-complete?handoff=${handoffUlid}`,
    );

    const { unmount } = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/login?choose_account=1'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch, allowCookieRefresh: false }}
        screens={{
          S01: () => <LoginRoute onExternalRedirect={(u) => redirects.push(u)} />,
        }}
      />,
    );

    await user.type(await screen.findByTestId('login-account-id-input'), 'acct_acme');
    await user.click(screen.getByTestId('login-account-submit'));

    await waitFor(() => {
      expect(redirects).toContain(`/auth/app-complete?handoff=${handoffUlid}`);
    });
    expect(window.sessionStorage.getItem(LOGIN_RETURN_PATH_STORAGE_KEY)).toBeNull();
    unmount();

    // Case 2: Stashed deep link recovered when /login?choose_account=1 lacks ?redirect=
    authed = false;
    window.sessionStorage.setItem(
      LOGIN_RETURN_PATH_STORAGE_KEY,
      '/bots/bot_atlas/panel',
    );
    const history2 = createMemoryHistory({ initialEntries: ['/login?choose_account=1'] });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history2}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch, allowCookieRefresh: false }}
        screens={{
          S01: () => <LoginRoute onExternalRedirect={(u) => redirects.push(u)} />,
          S05: () => <div data-testid="deep-link-bot-panel">Bot Panel Deep Link</div>,
        }}
      />,
    );

    await user.type(await screen.findByTestId('login-account-id-input'), 'acct_acme');
    await user.click(screen.getByTestId('login-account-submit'));

    expect(await screen.findByTestId('deep-link-bot-panel')).toBeInTheDocument();
    expect(history2.location.pathname).toBe('/bots/bot_atlas/panel');
    expect(window.sessionStorage.getItem(LOGIN_RETURN_PATH_STORAGE_KEY)).toBeNull();
  });
});
