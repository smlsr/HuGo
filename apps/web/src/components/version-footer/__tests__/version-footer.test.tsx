import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from '@tanstack/react-router';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { UI_BUILD_INFO, type FleetReport, type UiBuildInfo } from '../../../lib/buildinfo';
import { WebAppShell, type AuthUser } from '../../../app';
import {
  VersionFooter as AppVersionFooter,
  fetchFleetHealthFromApi as fetchAppFleetHealth,
} from '../../../app/VersionFooter';
import { formatWebDiagnostics } from '../AboutHugoDialog';
import { fetchFleetHealthFromApi as fetchBaseFleetHealth } from '../VersionFooter';

const OWNER_USER: AuthUser = {
  id: 'usr_owner',
  email: 'owner@acme.test',
  name: 'Acme Owner',
  accountId: 'acct_acme',
};

function makeFleetReport(info: UiBuildInfo, overrides?: Partial<FleetReport>): FleetReport {
  return {
    status: 'ok',
    service: 'hugo-cloud-api',
    mode: 'live',
    checkedAt: '2026-12-12T15:00:00Z',
    version: info.version,
    baseVersion: info.baseVersion,
    build: info.build,
    shortHash: info.shortHash,
    allUp: true,
    allVersionMatch: true,
    totalServices: 1,
    upServices: 1,
    matchedServices: 1,
    services: [
      {
        service: 'hugo-cloud-api',
        program: 'Platform',
        module: 'API',
        kind: 'gateway',
        status: 'ok',
        version: info.version,
        shortHash: info.shortHash,
        versionMatch: true,
      },
    ],
    runnerd: [],
    ...overrides,
  };
}

function createMockFetch(
  healthHandler: () => Promise<Response>,
  authenticated = true,
) {
  return vi.fn(async (input: Request): Promise<Response> => {
    const url = new URL(input.url, 'http://localhost');
    if (url.pathname === '/api/v1/healthz') {
      return healthHandler();
    }
    if (url.pathname === '/api/v1/me') {
      if (!authenticated) {
        return new Response(JSON.stringify({ code: 'unauthorized' }), { status: 401 });
      }
      return new Response(JSON.stringify(OWNER_USER), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (url.pathname === '/api/v1/me/permissions') {
      return new Response(
        JSON.stringify({
          permissions: [
            { obj: 'bot', act: 'read' },
            { obj: 'self', act: 'read' },
            { obj: 'billing', act: 'read' },
            { obj: 'platform', act: 'read' },
          ],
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
});

describe('CAP-UI-VERSION-FOOTER Web VersionFooter and About HuGo dialog', () => {
  it('TestAC1: renders stamped UI_BUILD_INFO footer on public and authenticated routes, opens About HuGo dialog with API parity, copies diagnostics, and navigates to /health', async () => {
    const user = userEvent.setup();
    const writeText = vi.fn(async (_text: string) => {});
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    });

    // Verify stamped UI_BUILD_INFO comes from tooling/buildinfo.mjs + root VERSION (5-part).
    expect(UI_BUILD_INFO.version.split('.')).toHaveLength(5);

    const routes = ['/login', '/', '/settings', '/portal/billing', '/operator', '/health'];
    for (const route of routes) {
      const history = createMemoryHistory({ initialEntries: [route] });
      const fetchMock = createMockFetch(async () =>
        new Response(JSON.stringify(makeFleetReport(UI_BUILD_INFO)), {
          status: 200,
          headers: {
            'Content-Type': 'application/json',
            'X-Hugo-Version': UI_BUILD_INFO.version,
            'X-Hugo-Commit': UI_BUILD_INFO.shortHash,
          },
        }),
      );

      const { unmount } = render(
        <WebAppShell
          buildInfo={UI_BUILD_INFO}
          history={history}
          queryClient={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
          apiOptions={{ fetch: fetchMock }}
        />,
      );

      const footer = await screen.findByTestId('app-version-footer');
      expect(footer).toBeInTheDocument();
      expect(screen.getByTestId('ui-version')).toHaveTextContent(`v${UI_BUILD_INFO.version}`);
      expect(screen.getByTestId('about-dialog-open')).toBeInTheDocument();
      expect(screen.queryByTestId('ui-version-update')).not.toBeInTheDocument();

      if (route === '/login') {
        // Open About HuGo dialog from footer on /login.
        await user.click(screen.getByTestId('about-dialog-open'));

        const dialog = await screen.findByTestId('about-dialog');
        expect(dialog).toBeInTheDocument();
        expect(screen.getByTestId('about-dialog-version')).toHaveTextContent(
          UI_BUILD_INFO.version,
        );
        expect(screen.getByTestId('about-dialog-api-version')).toHaveTextContent(
          UI_BUILD_INFO.version,
        );
        await waitFor(() => {
          expect(screen.getByTestId('about-dialog-parity')).toHaveTextContent('MATCH');
        });

        // Copy diagnostics string.
        await user.click(screen.getByTestId('about-version-copy'));
        const expectedDiag = formatWebDiagnostics(
          UI_BUILD_INFO,
          makeFleetReport(UI_BUILD_INFO),
          { version: UI_BUILD_INFO.version, commit: UI_BUILD_INFO.shortHash },
        );
        expect(writeText).toHaveBeenCalledWith(expectedDiag);
        expect(screen.getByTestId('about-version-copy')).toHaveTextContent('Copied');

        // Navigate to /health from About dialog.
        await user.click(screen.getByTestId('about-open-health'));
        expect(await screen.findByTestId('system-health-page')).toBeInTheDocument();
        expect(history.location.pathname).toBe('/health');
      }

      unmount();
    }
  });

  it('TestAC1_DriftAndUnreachable: shows DRIFT parity and ui-version-update on version mismatch, and UNREACHABLE when API is down', async () => {
    const user = userEvent.setup();
    const onReload = vi.fn();

    const driftedVersion = `${UI_BUILD_INFO.baseVersion}.${Number(UI_BUILD_INFO.build) + 1}.deadbeef0`;
    const driftFetch = createMockFetch(async () =>
      new Response(
        JSON.stringify(
          makeFleetReport(UI_BUILD_INFO, {
            version: driftedVersion,
            shortHash: 'deadbeef0',
          }),
        ),
        {
          status: 200,
          headers: {
            'Content-Type': 'application/json',
            'X-Hugo-Version': driftedVersion,
            'X-Hugo-Commit': 'deadbeef0',
          },
        },
      ),
    );

    const { unmount } = render(
      <WebAppShell
        buildInfo={UI_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
        apiOptions={{ fetch: driftFetch }}
        onReload={onReload}
      />,
    );

    const updateBtn = await screen.findByTestId('ui-version-update');
    expect(updateBtn).toHaveTextContent('New version available — reload');
    expect(screen.getByTestId('ui-version')).toHaveTextContent(`v${UI_BUILD_INFO.version}`);

    await user.click(screen.getByTestId('about-dialog-open'));
    expect(await screen.findByTestId('about-dialog')).toBeInTheDocument();
    expect(screen.getByTestId('about-dialog-parity')).toHaveTextContent('DRIFT');
    expect(screen.getByTestId('about-dialog-api-version')).toHaveTextContent(driftedVersion);

    await user.click(screen.getByTestId('about-dialog-close'));
    await user.click(updateBtn);
    expect(onReload).toHaveBeenCalledTimes(1);
    unmount();

    // Unreachable backend -> UNREACHABLE parity and no false reload prompt.
    vi.spyOn(console, 'error').mockImplementation(() => {});
    const downFetch = createMockFetch(async () => new Response('down', { status: 503 }));
    render(
      <WebAppShell
        buildInfo={UI_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/login'] })}
        queryClient={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
        apiOptions={{ fetch: downFetch }}
      />,
    );

    await user.click(await screen.findByTestId('about-dialog-open'));
    expect(await screen.findByTestId('about-dialog-parity')).toHaveTextContent('UNREACHABLE');
    expect(screen.queryByTestId('ui-version-update')).not.toBeInTheDocument();
  });

  it('TestAC1_DockerEntryGraphIsolation: components/version-footer avoids @hugo/* workspace imports excluded by web.Dockerfile', () => {
    const here = path.dirname(fileURLToPath(import.meta.url));
    const versionFooterDir = path.resolve(here, '..');
    const filesToCheck = [
      path.join(versionFooterDir, 'AboutHugoDialog.tsx'),
      path.join(versionFooterDir, 'VersionFooter.tsx'),
      path.join(versionFooterDir, 'index.ts'),
      path.resolve(versionFooterDir, '../VersionFooter.tsx'),
    ];
    const forbidden = /from\s+['"](?:@hugo\/|\.\.\/ui\b|\.\.\/\.\.\/app\/)/;
    for (const file of filesToCheck) {
      const content = fs.readFileSync(file, 'utf8');
      expect(forbidden.test(content), `${file} must not import workspace-only packages`).toBe(false);
    }
  });

  it('TestAC1_StandaloneVersionFooterFallbackWithoutProvider: app/VersionFooter falls back to default fetch client when rendered without ApiClientProvider or client prop', async () => {
    const user = userEvent.setup();
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () =>
      new Response(JSON.stringify(makeFleetReport(UI_BUILD_INFO)), {
        status: 200,
        headers: {
          'Content-Type': 'application/json',
          'X-Hugo-Version': UI_BUILD_INFO.version,
          'X-Hugo-Commit': UI_BUILD_INFO.shortHash,
        },
      }),
    );

    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const rootRoute = createRootRoute({
      component: () => <AppVersionFooter buildInfo={UI_BUILD_INFO} />,
    });
    const healthRoute = createRoute({
      getParentRoute: () => rootRoute,
      path: '/health',
      component: () => <div data-testid="health-stub">Health</div>,
    });
    const indexRoute = createRoute({
      getParentRoute: () => rootRoute,
      path: '/',
      component: () => <div />,
    });
    const router = createRouter({
      routeTree: rootRoute.addChildren([indexRoute, healthRoute]),
      history: createMemoryHistory({ initialEntries: ['/'] }),
    });

    render(
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );

    await user.click(await screen.findByTestId('about-dialog-open'));
    expect(await screen.findByTestId('about-dialog')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByTestId('about-dialog-parity')).toHaveTextContent('MATCH');
    });
    expect(screen.getByTestId('about-dialog-api-version')).toHaveTextContent(
      UI_BUILD_INFO.version,
    );
    expect(fetchSpy).toHaveBeenCalledWith(
      '/api/v1/healthz?all=true',
      expect.objectContaining({ method: 'GET' }),
    );

    const baseReport = await fetchBaseFleetHealth(null);
    expect(baseReport.version).toBe(UI_BUILD_INFO.version);
    const appReport = await fetchAppFleetHealth(null);
    expect(appReport.version).toBe(UI_BUILD_INFO.version);
  });
});
