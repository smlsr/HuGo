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
import { HealthRoute, type FleetReport } from './index';

const STUB_BUILD_INFO = {
  version: '0.1.0.210.4ec9fcc71',
  baseVersion: '0.1.0',
  build: '210',
  commit: '4ec9fcc7103ba92c200e8b838233dc5bcba70c15',
  shortHash: '4ec9fcc71',
  buildDate: '2026-12-12T18:00:00Z',
};

function makeFleetReport(overrides: Partial<FleetReport> = {}): FleetReport {
  return {
    status: 'ok',
    service: 'hugo-cloud-api',
    mode: 'live',
    checkedAt: '2026-12-12T18:05:00Z',
    version: STUB_BUILD_INFO.version,
    baseVersion: STUB_BUILD_INFO.baseVersion,
    build: STUB_BUILD_INFO.build,
    shortHash: STUB_BUILD_INFO.shortHash,
    schemaVersion: '0018',
    allUp: true,
    allVersionMatch: true,
    totalServices: 3,
    upServices: 3,
    matchedServices: 3,
    services: [
      {
        service: 'hugo-cloud-api',
        program: 'Platform',
        module: 'API',
        kind: 'gateway',
        status: 'ok',
        version: STUB_BUILD_INFO.version,
        build: STUB_BUILD_INFO.build,
        shortHash: STUB_BUILD_INFO.shortHash,
        buildDate: STUB_BUILD_INFO.buildDate,
        go: 'go1.26.12',
        uptimeSec: '1200',
        latencyMs: 4,
        versionMatch: true,
      },
      {
        service: 'computer-image',
        program: 'Compute',
        module: 'Image',
        kind: 'image',
        status: 'ok',
        version: STUB_BUILD_INFO.version,
        build: STUB_BUILD_INFO.build,
        shortHash: STUB_BUILD_INFO.shortHash,
        buildDate: STUB_BUILD_INFO.buildDate,
        versionMatch: true,
      },
      {
        service: 'plugins-bundle',
        program: 'Platform',
        module: 'Plugins',
        kind: 'bundle',
        status: 'ok',
        version: STUB_BUILD_INFO.version,
        build: STUB_BUILD_INFO.build,
        shortHash: STUB_BUILD_INFO.shortHash,
        buildDate: STUB_BUILD_INFO.buildDate,
        versionMatch: true,
      },
    ],
    runnerd: [
      {
        service: 'hugod-mac-1',
        program: 'Daemon',
        module: 'Bot',
        kind: 'daemon',
        status: 'ok',
        version: STUB_BUILD_INFO.version,
        versionMatch: true,
      },
    ],
    ...overrides,
  };
}

function renderHealthShell(opts: {
  initialPath?: string;
  permissions?: readonly PermissionCheck[];
  fetchImpl: typeof fetch;
  onReload?: () => void;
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
      permissions: toPermissionSet(
        opts.permissions ?? [
          { obj: 'self', act: 'read' },
          { obj: 'audit', act: 'read' },
          { obj: 'platform', act: 'read' },
        ],
      ),
      permissionsLoaded: true,
    },
  });
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const history = createMemoryHistory({ initialEntries: [opts.initialPath ?? '/health'] });

  const result = render(
    <WebAppShell
      apiClient={client}
      authController={auth}
      buildInfo={STUB_BUILD_INFO}
      history={history}
      queryClient={queryClient}
      onReload={opts.onReload}
      screens={{
        S21: () => (
          <HealthRoute
            buildInfo={STUB_BUILD_INFO}
            forcedState={opts.forcedState}
            refetchIntervalMs={false}
          />
        ),
      }}
    />,
  );
  return { ...result, history };
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
  onlineManager.setOnline(true);
  window.dispatchEvent(new Event('online'));
});

describe('WEB-HEALTH (S21: System Health & Build Versions)', () => {
  it('AC1: Given seeded owner@acme.test on /health, when system-health-refresh is activated, then report is refetched', async () => {
    const user = userEvent.setup();
    let healthCalls = 0;

    const fetchImpl = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        healthCalls += 1;
        return new Response(
          JSON.stringify(
            makeFleetReport({
              checkedAt: healthCalls > 2 ? '2026-12-12T18:10:00Z' : '2026-12-12T18:05:00Z',
            }),
          ),
          {
            status: 200,
            headers: {
              'Content-Type': 'application/json',
              'X-Hugo-Version': STUB_BUILD_INFO.version,
              'X-Hugo-Commit': STUB_BUILD_INFO.shortHash,
            },
          },
        );
      }
      return new Response('{}', { status: 404 });
    });

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input: RequestInfo | URL) => {
      const url = new URL(typeof input === 'string' ? input : input.toString(), 'http://localhost');
      if (url.pathname === '/healthz') {
        return new Response(
          JSON.stringify({
            service: 'hugo-web',
            status: 'ok',
            version: STUB_BUILD_INFO.version,
            build: STUB_BUILD_INFO.build,
            shortHash: STUB_BUILD_INFO.shortHash,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('{}', { status: 404 });
    });

    renderHealthShell({ fetchImpl });

    expect(await screen.findByTestId('health-row-hugo-cloud-api')).toBeInTheDocument();
    expect(screen.getByTestId('health-row-runnerd-hugod-mac-1')).toBeInTheDocument();
    expect(screen.getByTestId('system-health-status-pill')).toHaveTextContent('UP');

    const beforeCalls = healthCalls;
    await user.click(screen.getByTestId('system-health-refresh'));

    await waitFor(() => {
      expect(healthCalls).toBeGreaterThan(beforeCalls);
    });
  });

  it('AC2: When ui-version is activated opens /health, and ui-version-update reloads on fleet version drift', async () => {
    const user = userEvent.setup();
    const onReload = vi.fn();

    const fetchImpl = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return new Response(
          JSON.stringify(
            makeFleetReport({
              version: '0.1.0.215.abcdef123',
              build: '215',
              shortHash: 'abcdef123',
              allVersionMatch: false,
            }),
          ),
          {
            status: 200,
            headers: {
              'Content-Type': 'application/json',
              'X-Hugo-Version': '0.1.0.215.abcdef123',
              'X-Hugo-Commit': 'abcdef123',
            },
          },
        );
      }
      return new Response('{}', { status: 404 });
    });

    const { history } = renderHealthShell({
      initialPath: '/',
      fetchImpl,
      onReload,
    });

    const versionLink = await screen.findByTestId('ui-version');
    expect(versionLink).toHaveTextContent(`v${STUB_BUILD_INFO.version}`);
    await user.click(versionLink);

    expect(await screen.findByTestId('system-health-page')).toBeInTheDocument();
    expect(history.location.pathname).toBe('/health');

    const reloadBtn = await screen.findByTestId('ui-version-update');
    await user.click(reloadBtn);
    expect(onReload).toHaveBeenCalledTimes(1);

    // Version footer About dialog integrates cleanly on /health.
    await user.click(screen.getByTestId('about-dialog-open'));
    expect(await screen.findByTestId('about-dialog')).toBeInTheDocument();
    expect(screen.getByTestId('about-dialog-parity')).toHaveTextContent('DRIFT');
  });

  it('AC3: Given API answers 403 or client is offline, renders error/offline state with retry and no unhandled exception', async () => {
    const user = userEvent.setup();
    let attempt = 0;

    const fetchImpl = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        attempt += 1;
        if (attempt <= 2) {
          return new Response(
            JSON.stringify({ title: 'Forbidden', detail: 'Health detail denied', status: 403 }),
            { status: 403, headers: { 'Content-Type': 'application/problem+json' } },
          );
        }
        return new Response(JSON.stringify(makeFleetReport()), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    renderHealthShell({ fetchImpl });

    const retryBtn = await screen.findByTestId('system-health-retry');
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    expect(screen.getByText(/Health detail denied/)).toBeInTheDocument();

    await user.click(retryBtn);
    expect(await screen.findByTestId('system-health-table')).toBeInTheDocument();

    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });

    expect(await screen.findByTestId('system-health-status-pill')).toHaveTextContent('Offline');
    expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    expect(screen.getByTestId('system-health-retry')).toBeInTheDocument();
  });

  it('AC3b: Given /api/v1/healthz returns network outage or 502/503, renders unreachable degraded view with Web UI Bundle UP and DOWN service table', async () => {
    const consoleErrorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input: RequestInfo | URL) => {
      const url = new URL(typeof input === 'string' ? input : input.toString(), 'http://localhost');
      if (url.pathname === '/healthz') {
        return new Response(
          JSON.stringify({
            service: 'hugo-web',
            status: 'ok',
            version: STUB_BUILD_INFO.version,
            build: STUB_BUILD_INFO.build,
            shortHash: STUB_BUILD_INFO.shortHash,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('{}', { status: 404 });
    });

    // 1. Network exception -> unreachable degraded banner + live Web UI card + DOWN gateway row.
    const networkFailFetch = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        throw new TypeError('Failed to fetch');
      }
      return new Response('{}', { status: 404 });
    });

    const { unmount } = renderHealthShell({ fetchImpl: networkFailFetch });
    expect(await screen.findByTestId('system-health-unreachable')).toBeInTheDocument();
    expect(screen.getByTestId('health-card-ui')).toHaveTextContent('UP');
    expect(screen.getByTestId('health-row-hugo-web')).toHaveTextContent('UP');
    expect(screen.getByTestId('health-row-hugo-cloud-api')).toHaveTextContent('DOWN');
    expect(consoleErrorSpy).toHaveBeenCalledWith(expect.stringContaining('"message":"fleet.error"'));
    unmount();

    // 2. HTTP 503 gateway outage -> also degrades cleanly to unreachable banner + live Web UI card.
    const gatewayDownFetch = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return new Response(
          JSON.stringify({ title: 'Service Unavailable', status: 503 }),
          { status: 503, headers: { 'Content-Type': 'application/problem+json' } },
        );
      }
      return new Response('{}', { status: 404 });
    });

    const { unmount: unmount503 } = renderHealthShell({ fetchImpl: gatewayDownFetch });
    expect(await screen.findByTestId('system-health-unreachable')).toBeInTheDocument();
    expect(screen.getByTestId('health-row-hugo-web')).toHaveTextContent('UP');
    unmount503();

    // 3. HTTP 500 internal error -> fatal error state with retry (not unreachable banner).
    const serverErrorFetch = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return new Response(
          JSON.stringify({ title: 'Internal Server Error', detail: 'DB panic', status: 500 }),
          { status: 500, headers: { 'Content-Type': 'application/problem+json' } },
        );
      }
      return new Response('{}', { status: 404 });
    });

    renderHealthShell({ fetchImpl: serverErrorFetch });
    expect(await screen.findByTestId('system-health-retry')).toBeInTheDocument();
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    expect(screen.queryByTestId('system-health-unreachable')).not.toBeInTheDocument();
  });

  it('AC4: Given viewer@acme.test without platform:read, operator controls are hidden on /health and /admin/system/health is forbidden', async () => {
    const fetchImpl = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return new Response(JSON.stringify(makeFleetReport()), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    const { history } = renderHealthShell({
      permissions: [{ obj: 'self', act: 'read' }],
      fetchImpl,
    });

    expect(await screen.findByTestId('system-health-table')).toBeInTheDocument();
    expect(screen.queryByTestId('health-open-operator')).not.toBeInTheDocument();

    await act(async () => {
      history.push('/admin/system/health');
    });
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
  });

  it('AC5 & AC6: Renders loading and empty lifecycle states cleanly with text status labels', async () => {
    const fetchImpl = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return new Response(
          JSON.stringify(
            makeFleetReport({
              totalServices: 0,
              upServices: 0,
              matchedServices: 0,
              services: [],
              runnerd: [],
            }),
          ),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('{}', { status: 404 });
    });

    const { unmount } = renderHealthShell({ fetchImpl, forcedState: 'loading' });
    expect(await screen.findByTestId('system-health-page')).toBeInTheDocument();
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    expect(screen.getByTestId('system-health-status-pill')).toHaveTextContent('Loading');
    unmount();

    renderHealthShell({ fetchImpl, forcedState: 'empty' });
    expect(await screen.findByTestId('system-health-page')).toBeInTheDocument();
    expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    expect(screen.getByTestId('system-health-status-pill')).toHaveTextContent('Empty');
  });
});
