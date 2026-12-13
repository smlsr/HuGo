import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  ApiClientProvider,
  AuthProvider,
  createAuthController,
  createHugoApiClient,
  createMemoryTokenStore,
  toPermissionSet,
  type PermissionCheck,
} from '../../../app';
import { PortalTokenPoliciesPage, type TokenPolicy } from '../PortalTokenPoliciesPage';

const SAMPLE_POLICIES: TokenPolicy[] = [
  {
    token_class: 'web_session',
    access_ttl_seconds: 900,
    max_lifetime_seconds: 2592000,
    idle_expiry_seconds: 604800,
    reauth_notify_before_seconds: 300,
    reauth_grace_sec: 300,
    platform_min_access_ttl_seconds: 60,
    platform_max_lifetime_seconds: 7776000,
    updated_at: '2026-12-12T12:00:00Z',
  },
  {
    token_class: 'interactive_app',
    access_ttl_seconds: 900,
    max_lifetime_seconds: 2592000,
    idle_expiry_seconds: 1209600,
    reauth_notify_before_seconds: 300,
    reauth_grace_sec: 300,
    platform_min_access_ttl_seconds: 60,
    platform_max_lifetime_seconds: 7776000,
    updated_at: '2026-12-12T12:00:00Z',
  },
  {
    token_class: 'companion_daemon',
    access_ttl_seconds: 3600,
    max_lifetime_seconds: 2592000,
    idle_expiry_seconds: 604800,
    reauth_notify_before_seconds: 300,
    reauth_grace_sec: 300,
    platform_min_access_ttl_seconds: 300,
    platform_max_lifetime_seconds: 7776000,
    updated_at: '2026-12-12T12:00:00Z',
  },
  {
    token_class: 'subagent_worker',
    access_ttl_seconds: 900,
    max_lifetime_seconds: 86400,
    idle_expiry_seconds: 3600,
    reauth_notify_before_seconds: 300,
    reauth_grace_sec: 300,
    platform_min_access_ttl_seconds: 60,
    platform_max_lifetime_seconds: 604800,
    updated_at: '2026-12-12T12:00:00Z',
  },
  {
    token_class: 'api_key',
    access_ttl_seconds: 7776000,
    max_lifetime_seconds: 31536000,
    idle_expiry_seconds: 7776000,
    reauth_notify_before_seconds: 0,
    reauth_grace_sec: 0,
    platform_min_access_ttl_seconds: 300,
    platform_max_lifetime_seconds: 31536000,
    updated_at: '2026-12-12T12:00:00Z',
  },
];

function renderPage(opts: {
  permissions: readonly PermissionCheck[];
  fetchImpl: typeof fetch;
}) {
  const tokenStore = createMemoryTokenStore({ accessToken: 'test-token' });
  const { client } = createHugoApiClient({
    baseUrl: 'http://localhost',
    fetch: opts.fetchImpl,
    tokenStore,
  });
  const auth = createAuthController({
    apiClient: client,
    tokenStore,
    initialState: {
      status: 'authenticated',
      user: {
        id: '01J00000000000000000000001',
        email: 'owner@acme.test',
        name: 'Owner Acme',
        accountId: '01J00000000000000000000010',
      },
      permissions: toPermissionSet(opts.permissions),
      permissionsLoaded: true,
    },
  });
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider client={client}>
        <AuthProvider controller={auth}>
          <PortalTokenPoliciesPage />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('S45 PortalTokenPoliciesPage', () => {
  it('renders loading, ready table, class edit/select, save, and reset clickables for admin', async () => {
    const user = userEvent.setup();
    let stored = structuredClone(SAMPLE_POLICIES);

    const fetchMock = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const req = input as Request;
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/token-policies' && req.method === 'GET') {
        return new Response(JSON.stringify({ items: stored }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname.startsWith('/api/v1/token-policies/') && req.method === 'PUT') {
        const cls = url.pathname.split('/').pop() as TokenPolicy['token_class'];
        const body = (await req.json()) as Record<string, number>;
        const existing = stored.find((p) => p.token_class === cls)!;
        const updated: TokenPolicy = {
          ...existing,
          access_ttl_seconds: body.access_ttl_seconds,
          max_lifetime_seconds: body.max_lifetime_seconds,
          idle_expiry_seconds: body.idle_expiry_seconds,
          reauth_notify_before_seconds:
            body.reauth_notify_before_seconds ?? existing.reauth_notify_before_seconds,
          updated_at: '2026-12-12T12:05:00Z',
        };
        stored = stored.map((p) => (p.token_class === cls ? updated : p));
        return new Response(JSON.stringify(updated), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({}), { status: 404 });
    });

    renderPage({
      permissions: [
        { obj: 'token_policy', act: 'read' },
        { obj: 'token_policy', act: 'admin' },
      ],
      fetchImpl: fetchMock as unknown as typeof fetch,
    });

    // Loading state renders first.
    expect(screen.getByText('Loading')).toBeInTheDocument();

    // Ready table renders all 5 token classes.
    expect(await screen.findByTestId('token-policy-table')).toBeInTheDocument();
    expect(screen.getByTestId('token-policy-edit-web_session')).toBeInTheDocument();
    expect(screen.getByTestId('token-policy-edit-interactive_app')).toBeInTheDocument();
    expect(screen.getByTestId('token-policy-edit-companion_daemon')).toBeInTheDocument();
    expect(screen.getByTestId('token-policy-edit-subagent_worker')).toBeInTheDocument();
    expect(screen.getByTestId('token-policy-edit-api_key')).toBeInTheDocument();

    // Select subagent_worker via row edit button.
    await user.click(screen.getByTestId('token-policy-edit-subagent_worker'));
    expect(screen.getByTestId('token-policy-class-select')).toHaveValue('subagent_worker');
    expect(screen.getByTestId('token-policy-access-ttl')).toHaveValue(900);

    // Select companion_daemon via select dropdown, edit TTL, then reset.
    await user.selectOptions(screen.getByTestId('token-policy-class-select'), 'companion_daemon');
    const ttlInput = screen.getByTestId('token-policy-access-ttl');
    await user.clear(ttlInput);
    await user.type(ttlInput, '1800');
    await user.click(screen.getByTestId('token-policy-reset'));
    expect(ttlInput).toHaveValue(3600);
    expect(screen.getByTestId('token-policy-feedback')).toHaveTextContent('Reset unsaved changes');

    // Attempt to exceed platform max ceiling -> inline validation error shown.
    const maxInput = screen.getByTestId('token-policy-max-lifetime');
    await user.clear(maxInput);
    await user.type(maxInput, '99999999');
    await user.click(screen.getByTestId('token-policy-save'));
    expect(screen.getByTestId('token-policy-validation-error')).toHaveTextContent(
      'exceeds platform ceiling',
    );

    // Enter valid values and save -> PUT called and feedback shown.
    await user.clear(ttlInput);
    await user.type(ttlInput, '1800');
    await user.clear(maxInput);
    await user.type(maxInput, '1209600');
    const idleInput = screen.getByTestId('token-policy-idle-expiry');
    await user.clear(idleInput);
    await user.type(idleInput, '259200');
    await user.click(screen.getByTestId('token-policy-save'));

    expect(await screen.findByTestId('token-policy-feedback')).toHaveTextContent(
      'Saved Companion Daemon policy',
    );
    expect(screen.getByTestId('token-policy-row-companion_daemon')).toHaveTextContent('1800s');
  });

  it('hides save/reset and disables inputs for viewer without token_policy:admin', async () => {
    const fetchMock = vi.fn(async (): Promise<Response> => {
      return new Response(JSON.stringify({ items: SAMPLE_POLICIES }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    renderPage({
      permissions: [{ obj: 'token_policy', act: 'read' }],
      fetchImpl: fetchMock as unknown as typeof fetch,
    });

    expect(await screen.findByTestId('token-policy-table')).toBeInTheDocument();
    expect(screen.getByText('Read-only')).toBeInTheDocument();
    expect(screen.queryByTestId('token-policy-save')).not.toBeInTheDocument();
    expect(screen.queryByTestId('token-policy-reset')).not.toBeInTheDocument();
    expect(screen.getByTestId('token-policy-access-ttl')).toBeDisabled();
    expect(screen.getByTestId('token-policy-max-lifetime')).toBeDisabled();
    expect(screen.getByTestId('token-policy-idle-expiry')).toBeDisabled();
    expect(screen.getByTestId('token-policy-readonly-notice')).toBeInTheDocument();
  });

  it('renders empty, error+retry, and offline screen states', async () => {
    const user = userEvent.setup();
    let mode: 'empty' | 'error' | 'ready' = 'empty';
    const fetchMock = vi.fn(async (): Promise<Response> => {
      if (mode === 'empty') {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (mode === 'error') {
        return new Response(
          JSON.stringify({ detail: 'Backend unavailable', code: 'unavailable', status: 503 }),
          { status: 503, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ items: SAMPLE_POLICIES }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    // Empty state
    renderPage({
      permissions: [{ obj: 'token_policy', act: 'read' }],
      fetchImpl: fetchMock as unknown as typeof fetch,
    });
    expect(await screen.findByText('No token policies available')).toBeInTheDocument();
    cleanup();

    // Error state -> Retry recovers to ready
    mode = 'error';
    renderPage({
      permissions: [{ obj: 'token_policy', act: 'read' }],
      fetchImpl: fetchMock as unknown as typeof fetch,
    });
    expect(await screen.findByText('Backend unavailable')).toBeInTheDocument();
    mode = 'ready';
    await user.click(screen.getByTestId('token-policy-retry'));
    expect(await screen.findByTestId('token-policy-table')).toBeInTheDocument();

    // Offline state
    Object.defineProperty(window.navigator, 'onLine', { value: false, configurable: true });
    act(() => {
      window.dispatchEvent(new Event('offline'));
    });
    await waitFor(() => {
      expect(screen.getByText('Offline')).toBeInTheDocument();
    });
    Object.defineProperty(window.navigator, 'onLine', { value: true, configurable: true });
    act(() => {
      window.dispatchEvent(new Event('online'));
    });
  });
});
