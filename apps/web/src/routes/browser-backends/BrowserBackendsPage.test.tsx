import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { components } from '@hugo/api-client-ts';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import { AuthProvider, createAuthController, toPermissionSet, type PermissionCheck } from '../../app/auth';
import { BrowserBackendsPage } from './BrowserBackendsPage';
import { ProviderLiveViewFrame, validateLiveViewUrl } from './ProviderLiveViewFrame';

type BrowserBackend = components['schemas']['BrowserBackend'];
type BrowserRoutingPolicy = components['schemas']['BrowserRoutingPolicy'];

const SEEDED_BACKENDS: BrowserBackend[] = [
  {
    id: '01JBRW00000000000000000001',
    name: 'Host Playwright Persistent',
    kind: 'playwright-persistent-mcp',
    tier: 'tier2_local_portal',
    runs_on: 'host',
    enabled: true,
    credential_source: 'none',
    has_secret: false,
    health: 'healthy',
    version: 1,
    created_at: '2026-12-01T10:00:00Z',
    updated_at: '2026-12-10T10:00:00Z',
  },
  {
    id: '01JBRW00000000000000000002',
    name: 'Browserbase Cloud Stealth',
    kind: 'browserbase-mcp',
    tier: 'tier3_cloud_stealth',
    runs_on: 'cloud',
    enabled: true,
    endpoint_url: 'https://mcp.browserbase.test',
    credential_source: 'byok',
    has_secret: true,
    health: 'healthy',
    version: 2,
    created_at: '2026-12-02T10:00:00Z',
    updated_at: '2026-12-11T10:00:00Z',
  },
];

const SEEDED_ORG_ROUTING: BrowserRoutingPolicy = {
  id: '01JROUTEORG000000000000001',
  scope: 'org',
  mode: 'auto',
  offline_fallback: 'queue_and_notify',
  snapshot_first: true,
  screenshot_mode: 'on_demand',
  rules: [
    {
      id: 'rule-intranet',
      priority: 10,
      domain_pattern: '*.corp.acme.test',
      mode: 'local_only',
      offline_fallback: 'queue_and_notify',
      locked: true,
    },
  ],
  version: 3,
  updated_at: '2026-12-11T10:00:00Z',
};

function renderBrowserBackends({
  permissions,
  customFetch,
  initialBotId,
}: {
  permissions: PermissionCheck[];
  customFetch: typeof fetch;
  initialBotId?: string;
}) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const bundle = createHugoApiClient({ fetch: customFetch, baseUrl: '' });
  const authController = createAuthController({
    apiClient: bundle.client,
    tokenStore: bundle.tokenStore,
    initialState: {
      status: 'authenticated',
      user: {
        id: '01JUSEROWNER00000000000001',
        accountId: '01JACME0000000000000000001',
        email: 'owner@acme.test',
        name: 'Acme Owner',
      },
      permissions: toPermissionSet(permissions),
      permissionsLoaded: true,
    },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider bundle={bundle}>
        <AuthProvider controller={authController}>
          <BrowserBackendsPage initialBotId={initialBotId} />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  Object.defineProperty(window.navigator, 'onLine', {
    configurable: true,
    value: true,
  });
});

describe('CAP-BRW-WEB S34 BrowserBackendsPage & ProviderLiveViewFrame', () => {
  it('AC1: displays seeded backend cards with text status badges and zero plaintext secrets', async () => {
    const stubFetch: typeof fetch = async (input) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      if (url.includes('/api/v1/browser/routing')) {
        return new Response(JSON.stringify(SEEDED_ORG_ROUTING), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({ items: SEEDED_BACKENDS }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    };

    renderBrowserBackends({
      permissions: [
        { obj: 'browser_backend', act: 'read' },
        { obj: 'browser_routing', act: 'read' },
      ],
      customFetch: stubFetch,
    });

    expect(await screen.findByText('Host Playwright Persistent')).toBeInTheDocument();
    expect(screen.getByText('Browserbase Cloud Stealth')).toBeInTheDocument();
    expect(screen.getAllByText('Healthy').length).toBeGreaterThanOrEqual(2);
    expect(screen.getByText(/Secret configured \(write-only\)/)).toBeInTheDocument();
  });

  it('AC2: runs browser-backend-test and routing-preview-run for intranet.corp.acme.test with host offline', async () => {
    const user = userEvent.setup();
    const stubFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const parsed = new URL(url, 'http://localhost');

      if (parsed.pathname === '/api/v1/browser/backends' && method === 'GET') {
        return new Response(JSON.stringify({ items: SEEDED_BACKENDS }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname === '/api/v1/browser/routing' && method === 'GET') {
        return new Response(JSON.stringify(SEEDED_ORG_ROUTING), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname.endsWith('/test') && method === 'POST') {
        return new Response(
          JSON.stringify({
            backend_id: '01JBRW00000000000000000001',
            kind: 'playwright-persistent-mcp',
            ok: true,
            health: 'healthy',
            latency_ms: 42,
            message: 'MCP ping ok',
            checked_at: '2026-12-12T18:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (parsed.pathname === '/api/v1/browser/routing/preview' && method === 'POST') {
        return new Response(
          JSON.stringify({
            tier: 'tier2_local_portal',
            mode: 'local_only',
            backend_kind: 'playwright-persistent-mcp',
            runs_on: 'host',
            offline_action: 'queue_and_notify',
            matched_scope: 'org',
            locked: true,
            snapshot_first: true,
            screenshot_mode: 'on_demand',
            reason: 'Matched org locked *.corp.acme.test rule; host offline -> queue_and_notify',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    };

    renderBrowserBackends({
      permissions: [
        { obj: 'browser_backend', act: 'read' },
        { obj: 'browser_backend', act: 'write' },
        { obj: 'browser_routing', act: 'read' },
      ],
      customFetch: stubFetch,
    });

    expect(await screen.findByText('Host Playwright Persistent')).toBeInTheDocument();

    const testBtns = screen.getAllByTestId('browser-backend-test');
    await user.click(testBtns[0]!);
    expect(await screen.findByTestId('browser-probe-result-01JBRW00000000000000000001')).toHaveTextContent(
      '42 ms',
    );

    await user.click(screen.getByTestId('routing-preview-run'));
    const preview = await screen.findByTestId('routing-preview-result');
    expect(preview).toHaveTextContent('local_only');
    expect(preview).toHaveTextContent('queue_and_notify');
    expect(preview).toHaveTextContent('playwright-persistent-mcp');
  });

  it('AC3: viewer@acme.test sees admin and write controls hidden/disabled', async () => {
    const stubFetch: typeof fetch = async (input) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      if (url.includes('/api/v1/browser/routing')) {
        return new Response(JSON.stringify(SEEDED_ORG_ROUTING), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({ items: SEEDED_BACKENDS }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    };

    renderBrowserBackends({
      permissions: [
        { obj: 'browser_backend', act: 'read' },
        { obj: 'browser_routing', act: 'read' },
      ],
      customFetch: stubFetch,
    });

    expect(await screen.findByText('Host Playwright Persistent')).toBeInTheDocument();
    expect(screen.queryByTestId('browser-backend-add')).not.toBeInTheDocument();
    expect(screen.queryByTestId('browser-backend-toggle')).not.toBeInTheDocument();
    expect(screen.queryByTestId('browser-backend-test')).not.toBeInTheDocument();
    expect(screen.queryByTestId('routing-rule-save')).not.toBeInTheDocument();
    expect(screen.getByTestId('devtools-optin-toggle')).toHaveAttribute('aria-disabled', 'true');
  });

  it('AC4: exercises all 11 S34 clickables, enforces VPN safety validation, clears BYOK secret, and renders ProviderLiveViewFrame', async () => {
    const user = userEvent.setup();
    const BYOK_SECRET = 'bb_live_secret_do_not_leak_999';
    const backends = SEEDED_BACKENDS.map((b) => ({ ...b }));
    let orgPolicy = { ...SEEDED_ORG_ROUTING, rules: [...SEEDED_ORG_ROUTING.rules] };

    const stubFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const parsed = new URL(url, 'http://localhost');

      if (parsed.pathname === '/api/v1/browser/backends' && method === 'GET') {
        return new Response(JSON.stringify({ items: backends }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname === '/api/v1/browser/backends' && method === 'POST') {
        const raw = input instanceof Request ? await input.text() : String(init?.body ?? '{}');
        const body = JSON.parse(raw) as Partial<BrowserBackend>;
        const nextNum = backends.length + 1;
        const created: BrowserBackend = {
          id: `01JBRW0000000000000000000${nextNum}`,
          name: body.name ?? 'Kernel Stealth Pool',
          kind: body.kind ?? 'kernel-mcp',
          tier:
            body.kind === 'chrome-devtools-mcp' ? 'tier2_local_portal' : 'tier3_cloud_stealth',
          runs_on: body.runs_on ?? (body.kind === 'chrome-devtools-mcp' ? 'host' : 'cloud'),
          enabled: body.enabled ?? true,
          endpoint_url: body.endpoint_url,
          credential_source: body.credential_source ?? 'byok',
          has_secret: body.credential_source === 'byok',
          health: 'unknown',
          version: 1,
          created_at: '2026-12-12T18:00:00Z',
          updated_at: '2026-12-12T18:00:00Z',
        };
        backends.push(created);
        return new Response(JSON.stringify(created), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      const patchMatch = /^\/api\/v1\/browser\/backends\/([^/]+)$/.exec(parsed.pathname);
      if (patchMatch && method === 'PATCH') {
        const raw = input instanceof Request ? await input.text() : String(init?.body ?? '{}');
        const body = JSON.parse(raw) as { enabled?: boolean };
        const idx = backends.findIndex((b) => b.id === patchMatch[1]);
        backends[idx] = {
          ...backends[idx]!,
          enabled: typeof body.enabled === 'boolean' ? body.enabled : !backends[idx]!.enabled,
          version: backends[idx]!.version + 1,
        };
        return new Response(JSON.stringify(backends[idx]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname === '/api/v1/browser/routing' && method === 'GET') {
        return new Response(JSON.stringify(orgPolicy), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname === '/api/v1/browser/routing' && method === 'PUT') {
        const raw = input instanceof Request ? await input.text() : String(init?.body ?? '{}');
        const body = JSON.parse(raw) as Partial<BrowserRoutingPolicy>;
        orgPolicy = {
          ...orgPolicy,
          mode: body.mode ?? orgPolicy.mode,
          rules: body.rules ?? orgPolicy.rules,
          version: orgPolicy.version + 1,
        };
        return new Response(JSON.stringify(orgPolicy), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname === '/api/v1/bots/atlas/browser-routing' && method === 'GET') {
        return new Response(
          JSON.stringify({ ...orgPolicy, id: 'bot-route-1', scope: 'bot', bot_id: 'atlas' }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    };

    const view = renderBrowserBackends({
      permissions: [
        { obj: 'browser_backend', act: 'read' },
        { obj: 'browser_backend', act: 'write' },
        { obj: 'browser_backend', act: 'admin' },
        { obj: 'browser_routing', act: 'read' },
        { obj: 'browser_routing', act: 'write' },
        { obj: 'browser_routing', act: 'admin' },
      ],
      customFetch: stubFetch,
    });

    expect(await screen.findByText('Host Playwright Persistent')).toBeInTheDocument();

    // 1 & 2: browser-backend-add + browser-backend-save (secret cleared, zero plaintext in DOM)
    await user.click(screen.getByTestId('browser-backend-add'));
    await user.type(screen.getByTestId('browser-backend-name-input'), 'Kernel Stealth Pool');
    await user.selectOptions(screen.getByTestId('browser-backend-kind-select'), 'kernel-mcp');
    await user.type(screen.getByTestId('browser-backend-secret-input'), BYOK_SECRET);
    await user.click(screen.getByTestId('browser-backend-save'));
    expect(await screen.findByText('Kernel Stealth Pool')).toBeInTheDocument();
    expect(document.body.innerHTML).not.toContain(BYOK_SECRET);

    // 3: browser-backend-toggle
    const toggleBtns = screen.getAllByTestId('browser-backend-toggle');
    await user.click(toggleBtns[0]!);
    expect(await screen.findByTestId('browser-action-banner')).toHaveTextContent('disabled');

    // 4 & 5: devtools-optin-toggle creates/patches chrome-devtools-mcp backend; devtools-revoke-tabs is truthfully disabled (local hugod only)
    await user.click(screen.getByTestId('devtools-optin-toggle'));
    expect(await screen.findByTestId('devtools-loopback-warning')).toBeInTheDocument();
    expect(screen.getByTestId('devtools-revoke-tabs')).toBeDisabled();
    expect(screen.getByTestId('devtools-revoke-tabs')).toHaveTextContent(/requires local hugod/i);

    // 6, 7, 8, 9: routing-scope-pick, routing-mode-pick, routing-rule-add (inline VPN guard), routing-rule-save
    await user.selectOptions(screen.getByTestId('routing-scope-pick'), 'bot');
    expect(await screen.findByTestId('routing-bot-id-input')).toBeInTheDocument();
    await user.selectOptions(screen.getByTestId('routing-scope-pick'), 'org');

    await user.selectOptions(screen.getByTestId('routing-mode-pick'), 'auto');
    await user.type(screen.getByTestId('routing-rule-pattern-input'), '*.internal.acme.test');
    await user.selectOptions(screen.getByTestId('routing-rule-mode-select'), 'local_only');
    await user.selectOptions(
      screen.getByTestId('routing-rule-fallback-select'),
      'fallback_cloud_stealth',
    );
    await user.click(screen.getByTestId('routing-rule-add'));
    expect(screen.getByTestId('routing-rule-validation-error')).toHaveTextContent(
      'local_only rules cannot use fallback_cloud_stealth',
    );

    await user.selectOptions(screen.getByTestId('routing-rule-fallback-select'), 'queue_and_notify');
    await user.click(screen.getByTestId('routing-rule-add'));
    await user.click(screen.getByTestId('routing-rule-save'));
    expect(await screen.findByTestId('browser-action-banner')).toHaveTextContent(
      'Saved organization routing policy v4',
    );
    view.unmount();

    // Shared ProviderLiveViewFrame for S07 (cross-origin absolute HTTPS URL + sign_in:write permission)
    const onTakeover = vi.fn();
    const onHandback = vi.fn();
    const onSignInFinish = vi.fn();
    const futureExpiry = new Date(Date.now() + 180_000).toISOString();
    const liveBundle = createHugoApiClient({ fetch: stubFetch, baseUrl: '' });
    const liveAuth = createAuthController({
      apiClient: liveBundle.client,
      tokenStore: liveBundle.tokenStore,
      initialState: {
        status: 'authenticated',
        user: { id: '01JUSEROWNER00000000000001', email: 'owner@acme.test' },
        permissions: toPermissionSet([{ obj: 'sign_in', act: 'write' }]),
        permissionsLoaded: true,
      },
    });

    render(
      <ApiClientProvider bundle={liveBundle}>
        <AuthProvider controller={liveAuth}>
          <ProviderLiveViewFrame
            liveViewUrl="https://live.browserbase.test/session/tok_123"
            backendKind="browserbase-mcp"
            expiresAt={futureExpiry}
            onTakeover={onTakeover}
            onHandback={onHandback}
            onSignInFinish={onSignInFinish}
          />
        </AuthProvider>
      </ApiClientProvider>,
    );

    const iframe = screen.getByTestId('provider-live-view-iframe');
    expect(iframe).toHaveAttribute('src', 'https://live.browserbase.test/session/tok_123');
    expect(iframe).toHaveAttribute('sandbox', 'allow-scripts allow-forms allow-same-origin');
    expect(iframe).toHaveAttribute('data-interactive', 'false');
    expect(screen.getByTestId('provider-live-view-shield')).toBeInTheDocument();
    expect(screen.getByTestId('provider-live-view-badge')).toHaveTextContent('Backend: Browserbase');
    expect(screen.getByTestId('provider-live-view-countdown')).toHaveTextContent(/remaining/);

    await user.click(screen.getByTestId('screen-takeover'));
    expect(onTakeover).toHaveBeenCalledTimes(1);
    expect(screen.queryByTestId('provider-live-view-shield')).not.toBeInTheDocument();
    expect(iframe).toHaveAttribute('data-interactive', 'true');
    await user.click(screen.getByTestId('screen-handback'));
    expect(onHandback).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId('provider-live-view-shield')).toBeInTheDocument();
    await user.click(screen.getByTestId('signin-finish'));
    expect(onSignInFinish).toHaveBeenCalledTimes(1);
  });

  it('AC5: renders all 5 screen states (loading, empty, error, ready, offline)', async () => {
    let resolvePending: (res: Response) => void = () => {};
    const pendingView = renderBrowserBackends({
      permissions: [{ obj: 'browser_backend', act: 'read' }],
      customFetch: () =>
        new Promise<Response>((resolve) => {
          resolvePending = resolve;
        }),
    });
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    await act(async () => {
      resolvePending(
        new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      );
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
    pendingView.unmount();

    const errView = renderBrowserBackends({
      permissions: [{ obj: 'browser_backend', act: 'read' }],
      customFetch: async () => new Response(JSON.stringify({ detail: 'Backend down' }), { status: 500 }),
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    });
    errView.unmount();

    Object.defineProperty(window.navigator, 'onLine', { configurable: true, value: false });
    renderBrowserBackends({
      permissions: [{ obj: 'browser_backend', act: 'read' }],
      customFetch: async () => new Response(JSON.stringify({ items: [] }), { status: 200 }),
    });
    expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
  });

  it('Bugbot R1 #7, #8, #11, #13: enforces Live View URL/sandbox/sign_in:write gates, real DevTools PATCH, and routing-only/empty access', async () => {
    const user = userEvent.setup();

    // #7: URL validator mirrors internal/browser/live/takeover.go + flags same-origin
    expect(validateLiveViewUrl('/fake/browser-mcp/live-view/tok_123').ok).toBe(false);
    expect(validateLiveViewUrl('javascript:alert(1)').ok).toBe(false);
    expect(validateLiveViewUrl('https://user:pass@live.browserbase.test/s/1').ok).toBe(false);
    expect(validateLiveViewUrl('https://live.browserbase.test/devtools/browser/abc').ok).toBe(false);
    expect(validateLiveViewUrl('https://live.browserbase.test/s/1?api_key=leak').ok).toBe(false);
    expect(validateLiveViewUrl('https://live.browserbase.test/s/1#secret=leak').ok).toBe(false);
    const sameOriginRes = validateLiveViewUrl(
      'https://hugo.localtest.me/fake/browser-mcp/live-view/tok_123',
      'https://hugo.localtest.me',
    );
    expect(sameOriginRes).toEqual({
      ok: true,
      href: 'https://hugo.localtest.me/fake/browser-mcp/live-view/tok_123',
      isSameOrigin: true,
    });

    // #7 + #8: Same-origin drops allow-same-origin; viewer without sign_in:write sees zero takeover/finish buttons
    const dummyBundle = createHugoApiClient({ fetch: async () => new Response('{}'), baseUrl: '' });
    const viewerAuth = createAuthController({
      apiClient: dummyBundle.client,
      tokenStore: dummyBundle.tokenStore,
      initialState: {
        status: 'authenticated',
        user: { id: '01JVIEWER', email: 'viewer@acme.test' },
        permissions: toPermissionSet([
          { obj: 'sign_in', act: 'read' },
          { obj: 'computer', act: 'control' },
        ]),
        permissionsLoaded: true,
      },
    });
    const sameOriginUrl = `${window.location.origin}/fake/browser-mcp/live-view/tok_123`;
    const lvView = render(
      <ApiClientProvider bundle={dummyBundle}>
        <AuthProvider controller={viewerAuth}>
          <ProviderLiveViewFrame
            liveViewUrl={sameOriginUrl}
            backendKind="kernel-mcp"
            expiresAt={new Date(Date.now() + 60_000).toISOString()}
          />
        </AuthProvider>
      </ApiClientProvider>,
    );
    const sameIframe = screen.getByTestId('provider-live-view-iframe');
    expect(sameIframe).toHaveAttribute('sandbox', 'allow-scripts allow-forms');
    expect(screen.queryByTestId('screen-takeover')).not.toBeInTheDocument();
    expect(screen.queryByTestId('signin-finish')).not.toBeInTheDocument();
    expect(screen.getByTestId('provider-live-view-shield')).toBeInTheDocument();
    lvView.unmount();

    // Unsafe URL renders alert without mounting iframe
    const badView = render(
      <ApiClientProvider bundle={dummyBundle}>
        <AuthProvider controller={viewerAuth}>
          <ProviderLiveViewFrame
            liveViewUrl="javascript:alert(1)"
            backendKind="browserbase-mcp"
            expiresAt={new Date(Date.now() + 60_000).toISOString()}
          />
        </AuthProvider>
      </ApiClientProvider>,
    );
    expect(screen.getByTestId('provider-live-view-invalid-url')).toBeInTheDocument();
    expect(screen.queryByTestId('provider-live-view-iframe')).not.toBeInTheDocument();
    badView.unmount();

    // #13a: Routing-only permission (no browser_backend:read) does NOT hang in loading
    let backendsFetched = false;
    const routingOnlyView = renderBrowserBackends({
      permissions: [{ obj: 'browser_routing', act: 'read' }],
      customFetch: async (input) => {
        const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
        if (url.includes('/api/v1/browser/backends')) {
          backendsFetched = true;
          return new Response(JSON.stringify({ detail: 'forbidden' }), { status: 403 });
        }
        return new Response(JSON.stringify(SEEDED_ORG_ROUTING), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      },
    });
    expect(await screen.findByTestId('browser-routing-editor')).toBeInTheDocument();
    expect(screen.getByTestId('browser-routing-preview')).toBeInTheDocument();
    expect(document.querySelector('[data-state="loading"]')).not.toBeInTheDocument();
    expect(backendsFetched).toBe(false);
    routingOnlyView.unmount();

    // #13b + #11: With 0 backends, empty state renders while devtools-optin & routing remain accessible,
    // and existing chrome-devtools-mcp backend toggles via PATCH { version, enabled }.
    const patchedBodies: Array<Record<string, unknown>> = [];
    const devToolsItem: BrowserBackend = {
      id: '01JBRWDEVTOOLS000000000001',
      name: 'local-chrome-devtools',
      kind: 'chrome-devtools-mcp',
      tier: 'tier2_local_portal',
      runs_on: 'host',
      enabled: false,
      endpoint_url: 'http://127.0.0.1:9222',
      credential_source: 'none',
      has_secret: false,
      health: 'healthy',
      version: 4,
      created_at: '2026-12-10T10:00:00Z',
      updated_at: '2026-12-10T10:00:00Z',
    };
    const emptyBackendsView = renderBrowserBackends({
      permissions: [
        { obj: 'browser_backend', act: 'read' },
        { obj: 'browser_routing', act: 'read' },
      ],
      customFetch: async (input) => {
        const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
        if (url.includes('/api/v1/browser/routing')) {
          return new Response(JSON.stringify(SEEDED_ORG_ROUTING), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      },
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
    expect(screen.getByTestId('devtools-optin-panel')).toBeInTheDocument();
    expect(screen.getByTestId('browser-routing-editor')).toBeInTheDocument();
    emptyBackendsView.unmount();

    const patchView = renderBrowserBackends({
      permissions: [
        { obj: 'browser_backend', act: 'read' },
        { obj: 'browser_backend', act: 'admin' },
      ],
      customFetch: async (input, init) => {
        const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
        const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
        if (method === 'PATCH' && url.includes(devToolsItem.id)) {
          const raw = input instanceof Request ? await input.text() : String(init?.body ?? '{}');
          const body = JSON.parse(raw) as Record<string, unknown>;
          patchedBodies.push(body);
          devToolsItem.enabled = Boolean(body.enabled);
          devToolsItem.version += 1;
          return new Response(JSON.stringify(devToolsItem), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        return new Response(JSON.stringify({ items: [devToolsItem] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      },
    });
    await screen.findByText('local-chrome-devtools');
    await user.click(screen.getByTestId('devtools-optin-toggle'));
    await waitFor(() => {
      expect(patchedBodies.length).toBe(1);
    });
    expect(patchedBodies[0]).toEqual({ version: 4, enabled: true });
    patchView.unmount();
  });
});
