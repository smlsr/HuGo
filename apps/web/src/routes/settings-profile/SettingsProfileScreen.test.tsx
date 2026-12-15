import { createMemoryHistory } from '@tanstack/react-router';
import { QueryClient } from '@tanstack/react-query';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  WebAppShell,
  createAuthController,
  createHugoApiClient,
  createMemoryTokenStore,
  type AuthUser,
  type PermissionCheck,
} from '../../app';
import { SettingsProfileScreen } from './SettingsProfileScreen';

const OWNER_USER: AuthUser = {
  id: '01J00000000000000000000001',
  email: 'owner@acme.test',
  name: 'Acme Owner',
  accountId: '01J00000000000000000000A01',
};

const READ_WRITE_PERMS: readonly PermissionCheck[] = [
  { obj: 'self', act: 'read' },
  { obj: 'self', act: 'write' },
  { obj: 'profile', act: 'write' },
];

const READ_ONLY_PERMS: readonly PermissionCheck[] = [{ obj: 'self', act: 'read' }];

const INITIAL_PROFILE = {
  user_id: '01J00000000000000000000001',
  email: 'owner@acme.test',
  display_name: 'Acme Owner',
  first_name: 'Acme',
  last_name: 'Owner',
  age: 38,
  phone_number: '+14155550101',
  has_password: false,
  avatar_url: 'https://hugo.localtest.me/assets/avatars/owner-acme.png',
  locale: 'en-US',
  timezone: 'America/New_York',
  bio: 'Platform owner at Acme Robotics',
  job_title: 'Founder',
  notification_preferences: {
    reauth_alerts: true,
    approval_alerts: true,
    system_alerts: true,
  },
  updated_at: '2026-12-12T12:00:00Z',
};

const INITIAL_AUTH_METHODS = [
  {
    id: '01J0000000000000000000P001',
    idp: 'google',
    provider_preset: 'google',
    email: 'owner@acme.test',
    verified: true,
    linked_at: '2026-12-01T00:00:00Z',
  },
];

const INITIAL_TOKENS = [
  {
    id: '01J0000000000000000000S001',
    token_class: 'web_session',
    label: 'Web session',
    endpoint_kind: 'web',
    created_at: '2026-12-12T10:00:00Z',
    expires_at: '2026-12-19T10:00:00Z',
    reauth_required: false,
    current: true,
  },
  {
    id: '01J0000000000000000000S002',
    token_class: 'companion_daemon',
    label: 'MacBook Companion',
    endpoint_kind: 'companion',
    created_at: '2026-12-11T10:00:00Z',
    expires_at: '2026-12-20T10:00:00Z',
    reauth_required: true,
    current: false,
  },
];

const INITIAL_REAUTH = [
  {
    id: '01J0000000000000000000R001',
    token_class: 'companion_daemon',
    device_name: 'MacBook Companion',
    status: 'pending',
    reason: 'Companion refresh token expired',
    expires_at: '2026-12-12T20:00:00Z',
    created_at: '2026-12-12T18:00:00Z',
  },
];

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json' },
  });
}

function createProfileFetch(opts?: {
  profileStatus?: number;
  profileBody?: unknown;
  authMethodsStatus?: number | (() => number);
  tokensStatus?: number | (() => number);
  tokensPromise?: Promise<Response>;
  tokens?: typeof INITIAL_TOKENS;
  reauth?: typeof INITIAL_REAUTH;
  onPatch?: (body: Record<string, unknown>) => void;
  onPasswordPut?: (body: Record<string, unknown>) => void;
  onRevoke?: (tokenId: string) => void;
  onReauthDecision?: (requestId: string, decision: string) => void;
}) {
  let profile = opts?.profileBody !== undefined ? opts.profileBody : { ...INITIAL_PROFILE };
  let tokens = [...(opts?.tokens ?? INITIAL_TOKENS)];
  let reauth = [...(opts?.reauth ?? INITIAL_REAUTH)];

  return vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const req = input instanceof Request ? input : new Request(input, init);
    const url = new URL(req.url, 'http://localhost');
    const method = req.method.toUpperCase();

    if (url.pathname === '/api/v1/health/fleet') {
      return jsonResponse({
        status: 'ok',
        service: 'hugo-cloud-api',
        mode: 'live',
        checkedAt: '2026-12-12T18:00:00Z',
        version: '0.1.0.1.abcdef123',
        baseVersion: '0.1.0',
        build: '1',
        shortHash: 'abcdef123',
        allUp: true,
        allVersionMatch: true,
        totalServices: 1,
        upServices: 1,
        matchedServices: 1,
        services: [],
        runnerd: [],
      });
    }

    if (url.pathname === '/api/v1/me/profile' && method === 'GET') {
      if (opts?.profileStatus && opts.profileStatus >= 400) {
        return jsonResponse(
          { type: 'about:blank', title: 'Error', status: opts.profileStatus, code: 'internal', detail: 'Profile service failed' },
          opts.profileStatus,
        );
      }
      return jsonResponse(profile);
    }

    if (url.pathname === '/api/v1/me/profile' && method === 'PATCH') {
      const patch = (await req.json()) as Record<string, unknown>;
      opts?.onPatch?.(patch);
      profile = { ...(profile as Record<string, unknown>), ...patch };
      return jsonResponse(profile);
    }

    if (url.pathname === '/api/v1/me/password' && method === 'PUT') {
      const body = (await req.json()) as Record<string, unknown>;
      opts?.onPasswordPut?.(body);
      profile = { ...(profile as Record<string, unknown>), has_password: true };
      return jsonResponse({ updated: true });
    }

    if (url.pathname === '/api/v1/me/auth-methods' && method === 'GET') {
      const status =
        typeof opts?.authMethodsStatus === 'function'
          ? opts.authMethodsStatus()
          : opts?.authMethodsStatus;
      if (status && status >= 400) {
        return jsonResponse(
          {
            type: 'about:blank',
            title: 'Error',
            status,
            code: 'internal',
            detail: 'Auth methods unavailable',
          },
          status,
        );
      }
      return jsonResponse({ items: INITIAL_AUTH_METHODS });
    }

    if (url.pathname === '/api/v1/me/tokens' && method === 'GET') {
      if (opts?.tokensPromise) {
        return opts.tokensPromise;
      }
      const status =
        typeof opts?.tokensStatus === 'function' ? opts.tokensStatus() : opts?.tokensStatus;
      if (status && status >= 400) {
        return jsonResponse(
          {
            type: 'about:blank',
            title: 'Error',
            status,
            code: 'internal',
            detail: 'Sessions service failed',
          },
          status,
        );
      }
      return jsonResponse({ items: tokens });
    }

    const revokeMatch = url.pathname.match(/^\/api\/v1\/me\/tokens\/([^/]+)$/);
    if (revokeMatch && method === 'DELETE') {
      const tokenId = decodeURIComponent(revokeMatch[1] ?? '');
      opts?.onRevoke?.(tokenId);
      tokens = tokens.filter((t) => t.id !== tokenId);
      return new Response(null, { status: 204 });
    }

    if (url.pathname === '/api/v1/auth/reauth/requests' && method === 'GET') {
      return jsonResponse({ items: reauth });
    }

    const reauthMatch = url.pathname.match(/^\/api\/v1\/auth\/reauth\/requests\/([^/]+)\/approve$/);
    if (reauthMatch && method === 'POST') {
      const requestId = decodeURIComponent(reauthMatch[1] ?? '');
      const body = (await req.json()) as { decision: string };
      opts?.onReauthDecision?.(requestId, body.decision);
      reauth = reauth.filter((r) => r.id !== requestId);
      return jsonResponse({ id: requestId, status: body.decision === 'approve' ? 'approved' : 'denied', token_class: 'companion_daemon' });
    }

    return jsonResponse({ items: [] });
  });
}

function renderProfileRoute(opts: {
  fetchFn?: ReturnType<typeof createProfileFetch>;
  permissions?: readonly PermissionCheck[];
  initialPath?: string;
  forcedState?: 'loading' | 'empty' | 'error' | 'ready' | 'offline';
}) {
  const fetchFn = opts.fetchFn ?? createProfileFetch();
  const tokenStore = createMemoryTokenStore({ accessToken: 'tok_test' });
  const apiBundle = createHugoApiClient({ baseUrl: 'http://localhost', fetch: fetchFn, tokenStore });
  const perms = opts.permissions ?? READ_WRITE_PERMS;
  const auth = createAuthController({
    apiClient: apiBundle.client,
    tokenStore,
    initialState: {
      status: 'authenticated',
      user: OWNER_USER,
      permissions: new Set(perms.map((p) => `${p.obj}:${p.act}`)),
      permissionsLoaded: true,
    },
  });
  const history = createMemoryHistory({ initialEntries: [opts.initialPath ?? '/settings/profile'] });
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });

  return render(
    <WebAppShell
      apiClient={apiBundle.client}
      authController={auth}
      history={history}
      queryClient={queryClient}
      screens={
        opts.forcedState
          ? { S44: () => <SettingsProfileScreen forcedState={opts.forcedState} /> }
          : undefined
      }
    />,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('AC3: S44 Web SettingsProfileScreen', () => {
  it('renders all S44 test IDs, enforces read-only email, saves profile, revokes token, and answers reauth', async () => {
    const user = userEvent.setup();
    const onPatch = vi.fn();
    const onRevoke = vi.fn();
    const onReauthDecision = vi.fn();
    const fetchFn = createProfileFetch({ onPatch, onRevoke, onReauthDecision });

    renderProfileRoute({ fetchFn });

    await waitFor(() => {
      expect(screen.getByTestId('profile-display-name')).toHaveValue('Acme Owner');
    });

    const emailInput = screen.getByTestId('profile-email-readonly');
    expect(emailInput).toHaveValue('owner@acme.test');
    expect(emailInput).toHaveAttribute('readonly');

    expect(screen.getByTestId('profile-avatar-url')).toHaveValue(
      'https://hugo.localtest.me/assets/avatars/owner-acme.png',
    );
    expect(screen.getByTestId('profile-locale')).toHaveValue('en-US');
    expect(screen.getByTestId('profile-timezone')).toHaveValue('America/New_York');
    expect(screen.getByTestId('profile-bio')).toHaveValue('Platform owner at Acme Robotics');
    expect(screen.getByTestId('profile-job-title')).toHaveValue('Founder');
    expect(screen.getByTestId('profile-auth-methods')).toHaveTextContent('Google (google)');
    expect(screen.getByTestId('profile-tokens-list')).toHaveTextContent('MacBook Companion');
    expect(screen.getByTestId('profile-reauth-list')).toHaveTextContent('Companion refresh token expired');

    // Edit display name and timezone and save.
    const displayNameInput = screen.getByTestId('profile-display-name');
    await user.clear(displayNameInput);
    await user.type(displayNameInput, 'Ada Lovelace');

    const timezoneInput = screen.getByTestId('profile-timezone');
    await user.clear(timezoneInput);
    await user.type(timezoneInput, 'Europe/London');

    await user.click(screen.getByTestId('profile-save'));

    await waitFor(() => {
      expect(onPatch).toHaveBeenCalledTimes(1);
    });
    expect(onPatch.mock.calls[0]?.[0]).toMatchObject({
      display_name: 'Ada Lovelace',
      timezone: 'Europe/London',
    });
    expect(onPatch.mock.calls[0]?.[0]).not.toHaveProperty('email');
    expect(screen.getByTestId('profile-feedback')).toHaveTextContent('Profile changes saved.');

    // Revoke secondary companion token and assert visible removal.
    await user.click(screen.getByTestId('profile-token-revoke-01J0000000000000000000S002'));
    await waitFor(() => {
      expect(onRevoke).toHaveBeenCalledWith('01J0000000000000000000S002');
    });
    await waitFor(() => {
      expect(
        screen.queryByTestId('profile-token-revoke-01J0000000000000000000S002'),
      ).not.toBeInTheDocument();
    });

    // Approve pending reauth request and assert visible removal.
    await user.click(screen.getByTestId('profile-reauth-approve-01J0000000000000000000R001'));
    await waitFor(() => {
      expect(onReauthDecision).toHaveBeenCalledWith('01J0000000000000000000R001', 'approve');
    });
    await waitFor(() => {
      expect(
        screen.queryByTestId('profile-reauth-approve-01J0000000000000000000R001'),
      ).not.toBeInTheDocument();
    });
  });

  it('navigates from S22 /settings to S44 /settings/profile via settings-open-profile', async () => {
    const user = userEvent.setup();
    renderProfileRoute({ initialPath: '/settings' });

    const openProfileLink = await screen.findByTestId('settings-open-profile');
    await user.click(openProfileLink);

    await waitFor(() => {
      expect(screen.getByTestId('screen-settings-profile')).toBeInTheDocument();
      expect(screen.getByTestId('profile-display-name')).toHaveValue('Acme Owner');
    });
  });

  it('hides write actions when self:write permission is absent', async () => {
    renderProfileRoute({ permissions: READ_ONLY_PERMS });

    await waitFor(() => {
      expect(screen.getByTestId('profile-display-name')).toHaveValue('Acme Owner');
    });

    expect(screen.queryByTestId('profile-save')).not.toBeInTheDocument();
    expect(
      screen.queryByTestId('profile-token-revoke-01J0000000000000000000S001'),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByTestId('profile-reauth-approve-01J0000000000000000000R001'),
    ).not.toBeInTheDocument();
    expect(screen.getByTestId('profile-display-name')).toBeDisabled();
  });

  it('renders loading, empty, error, and offline lifecycle states with text status labels', async () => {
    for (const state of ['loading', 'empty', 'error', 'offline'] as const) {
      const { unmount } = renderProfileRoute({ forcedState: state });
      await waitFor(() => {
        const container = screen.getByTestId('screen-settings-profile');
        expect(container.querySelector(`[data-state="${state}"]`)).toBeInTheDocument();
      });
      const expectedLabel =
        state === 'loading'
          ? 'Loading'
          : state === 'empty'
            ? 'Empty'
            : state === 'error'
              ? 'Error'
              : 'Offline';
      expect(screen.getByTestId('profile-status-pill')).toHaveTextContent(expectedLabel);
      unmount();
    }
  });

  it('renders error state when GET /api/v1/me/profile fails', async () => {
    const fetchFn = createProfileFetch({ profileStatus: 500 });
    renderProfileRoute({ fetchFn });

    await waitFor(() => {
      expect(screen.getByTestId('profile-status-pill')).toHaveTextContent('Error');
      expect(screen.getByTestId('profile-retry')).toBeInTheDocument();
    });
  });

  it('renders explicit error state with retry when GET /api/v1/me/tokens fails instead of Ready + No active tokens', async () => {
    const user = userEvent.setup();
    let failTokens = true;
    const fetchFn = createProfileFetch({
      tokensStatus: () => (failTokens ? 500 : 200),
    });
    renderProfileRoute({ fetchFn });

    await waitFor(() => {
      expect(screen.getByTestId('profile-status-pill')).toHaveTextContent('Error');
      expect(screen.getByTestId('profile-retry')).toBeInTheDocument();
    });
    expect(screen.queryByText('No active tokens')).not.toBeInTheDocument();

    failTokens = false;
    await user.click(screen.getByTestId('profile-retry'));

    await waitFor(() => {
      expect(screen.getByTestId('profile-status-pill')).toHaveTextContent('Ready');
      expect(screen.getByTestId('profile-tokens-list')).toHaveTextContent('MacBook Companion');
    });
  });

  it('renders explicit error state with retry when GET /api/v1/me/auth-methods fails instead of Ready + empty auth methods', async () => {
    const user = userEvent.setup();
    let failAuthMethods = true;
    const fetchFn = createProfileFetch({
      authMethodsStatus: () => (failAuthMethods ? 500 : 200),
    });
    renderProfileRoute({ fetchFn });

    await waitFor(() => {
      expect(screen.getByTestId('profile-status-pill')).toHaveTextContent('Error');
      expect(screen.getByTestId('profile-retry')).toBeInTheDocument();
    });
    expect(screen.queryByText('No linked auth methods')).not.toBeInTheDocument();

    failAuthMethods = false;
    await user.click(screen.getByTestId('profile-retry'));

    await waitFor(() => {
      expect(screen.getByTestId('profile-status-pill')).toHaveTextContent('Ready');
      expect(screen.getByTestId('profile-auth-methods')).toHaveTextContent('Google (google)');
    });
  });

  it('keeps Loading state while GET /api/v1/me/tokens is pending after profile resolves', async () => {
    let resolveTokens: ((resp: Response) => void) | undefined;
    const tokensPromise = new Promise<Response>((resolve) => {
      resolveTokens = resolve;
    });
    const fetchFn = createProfileFetch({ tokensPromise });
    renderProfileRoute({ fetchFn });

    await waitFor(() => {
      expect(screen.getByTestId('profile-status-pill')).toHaveTextContent('Loading');
    });
    expect(screen.queryByText('No active tokens')).not.toBeInTheDocument();

    resolveTokens?.(jsonResponse({ items: INITIAL_TOKENS }));

    await waitFor(() => {
      expect(screen.getByTestId('profile-status-pill')).toHaveTextContent('Ready');
      expect(screen.getByTestId('profile-tokens-list')).toHaveTextContent('MacBook Companion');
    });
  });

  it('CR-049 AC5/AC6: updates required minimum profile fields and lets an SSO/JIT user set a password without current_password', async () => {
    const user = userEvent.setup();
    const patchedBodies: Array<Record<string, unknown>> = [];
    const passwordBodies: Array<Record<string, unknown>> = [];
    const fetchFn = createProfileFetch({
      onPatch: (b) => patchedBodies.push(b),
      onPasswordPut: (b) => passwordBodies.push(b),
    });

    renderProfileRoute({ fetchFn });

    await waitFor(() => {
      expect(screen.getByTestId('profile-first-name')).toHaveValue('Acme');
    });

    // AC6: update first_name, last_name, age, phone_number.
    await user.clear(screen.getByTestId('profile-first-name'));
    await user.type(screen.getByTestId('profile-first-name'), 'Jordan');
    await user.clear(screen.getByTestId('profile-last-name'));
    await user.type(screen.getByTestId('profile-last-name'), 'Rivera');
    await user.clear(screen.getByTestId('profile-age'));
    await user.type(screen.getByTestId('profile-age'), '34');
    await user.clear(screen.getByTestId('profile-phone-number'));
    await user.type(screen.getByTestId('profile-phone-number'), '+1 415-555-0199');
    await user.click(screen.getByTestId('profile-save'));

    await waitFor(() => {
      expect(patchedBodies.length).toBe(1);
    });
    expect(patchedBodies[0]).toMatchObject({
      first_name: 'Jordan',
      last_name: 'Rivera',
      age: 34,
      phone_number: '+1 415-555-0199',
    });

    // AC5: SSO/JIT user starts with has_password=false -> no current_password input required.
    expect(screen.getByTestId('profile-password-status')).toHaveTextContent('No password set');
    expect(screen.queryByTestId('profile-password-current')).not.toBeInTheDocument();

    await user.type(screen.getByTestId('profile-password-new'), 'LongSecurePass2026!');
    await user.type(screen.getByTestId('profile-password-confirm'), 'LongSecurePass2026!');
    await user.click(screen.getByTestId('profile-password-submit'));

    await waitFor(() => {
      expect(passwordBodies.length).toBe(1);
      expect(screen.getByTestId('profile-password-status')).toHaveTextContent('Password set');
    });
    expect(passwordBodies[0]).toEqual({ new_password: 'LongSecurePass2026!' });

    // Now that password is set, current password input is rendered for subsequent changes.
    await waitFor(() => {
      expect(screen.getByTestId('profile-password-current')).toBeInTheDocument();
    });
  });

  it('CR-049 AC4: renders shell-account-blocked-banner when authenticated user is on the Blocked / Deactivated plan', async () => {
    const fetchFn = createProfileFetch();
    const tokenStore = createMemoryTokenStore({ accessToken: 'test-blocked-token' });
    const { client } = createHugoApiClient({
      baseUrl: 'http://localhost',
      tokenStore,
      fetch: fetchFn,
    });
    const auth = createAuthController({
      apiClient: client,
      tokenStore,
      initialState: {
        status: 'authenticated',
        user: {
          ...OWNER_USER,
          planId: 'blocked',
          planName: 'Blocked / Deactivated',
          accountBlocked: true,
        },
        permissions: new Set(READ_WRITE_PERMS.map((p) => `${p.obj}:${p.act}`)),
        permissionsLoaded: true,
      },
    });
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const history = createMemoryHistory({ initialEntries: ['/settings/profile'] });

    render(
      <WebAppShell
        apiClient={client}
        authController={auth}
        queryClient={queryClient}
        history={history}
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId('shell-account-blocked-banner')).toBeInTheDocument();
    });
    expect(screen.getByTestId('shell-account-blocked-banner')).toHaveTextContent(
      'Blocked / Deactivated',
    );
  });
});
