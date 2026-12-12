import { createMemoryHistory } from '@tanstack/react-router';
import { QueryClient } from '@tanstack/react-query';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { FLEET_CHECK_INTERVAL_MS } from '../../lib/buildinfo';
import { WebAppShell, type AuthUser } from '../index';

const STUB_BUILD_INFO = {
  version: '0.1.0.184.9d6463c87',
  baseVersion: '0.1.0',
  build: '184',
  commit: '9d6463c87ba2689428e5228e939e458c44136826',
  shortHash: '9d6463c87',
  buildDate: '2026-10-27T14:00:00Z',
};

const OWNER_USER: AuthUser = {
  id: 'usr_owner',
  email: 'owner@acme.test',
  name: 'Acme Owner',
  accountId: 'acct_acme',
};

function makeFleetReport(version: string) {
  return {
    status: 'ok',
    service: 'hugo-cloud-api',
    mode: 'live',
    checkedAt: '2026-10-27T15:00:00Z',
    version,
    baseVersion: '0.1.0',
    build: '185',
    shortHash: version.split('.')[4] ?? 'aaaaaaaaa',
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
        version,
        versionMatch: true,
      },
    ],
    runnerd: [],
  };
}

function createAuthenticatedFetch(healthHandler: () => Promise<Response>) {
  return vi.fn(async (input: Request): Promise<Response> => {
    const url = new URL(input.url, 'http://localhost');
    if (url.pathname === '/api/v1/healthz') {
      return healthHandler();
    }
    if (url.pathname === '/api/v1/me') {
      return new Response(JSON.stringify(OWNER_USER), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (url.pathname === '/api/v1/me/permissions') {
      return new Response(
        JSON.stringify({ permissions: [{ obj: 'bot', act: 'read' }, { obj: 'self', act: 'read' }] }),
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

describe('UIF-WEB-SHELL VersionFooter (VERSIONING V8.8)', () => {
  it('AC2: Given the bundle version differs from the fleet reference, when checked, then the reload prompt shows', async () => {
    const user = userEvent.setup();
    const onReload = vi.fn();
    const history = createMemoryHistory({ initialEntries: ['/'] });

    const driftedFetch = createAuthenticatedFetch(async () =>
      new Response(JSON.stringify(makeFleetReport('0.1.0.185.aaaaaaaaa')), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
        apiOptions={{ fetch: driftedFetch }}
        onReload={onReload}
      />,
    );

    // Reload prompt appears when fleet reference differs from UI bundle version.
    const updateBtn = await screen.findByTestId('ui-version-update');
    expect(updateBtn).toHaveTextContent('New version available — reload');

    // ui-version text itself never changes on drift (VERSIONING V8.8).
    const versionLink = screen.getByTestId('ui-version');
    expect(versionLink).toHaveTextContent(`v${STUB_BUILD_INFO.version}`);

    // Clicking ui-version-update reloads the app.
    await user.click(updateBtn);
    expect(onReload).toHaveBeenCalledTimes(1);

    // Clicking ui-version opens /health.
    await user.click(versionLink);
    expect(await screen.findByTestId('system-health-page')).toBeInTheDocument();
    expect(history.location.pathname).toBe('/health');
  });

  it('hides reload prompt when versions match or backend is unreachable, and refreshes on fleet update', async () => {
    const user = userEvent.setup();
    expect(FLEET_CHECK_INTERVAL_MS).toBe(5 * 60 * 1000);

    // 1. Matching version -> no reload prompt.
    let currentFleetVersion = STUB_BUILD_INFO.version;
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const history = createMemoryHistory({ initialEntries: ['/health'] });

    const dynamicFetch = createAuthenticatedFetch(async () =>
      new Response(JSON.stringify(makeFleetReport(currentFleetVersion)), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );

    const { unmount } = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={queryClient}
        apiOptions={{ fetch: dynamicFetch }}
      />,
    );

    expect(await screen.findByTestId('system-health-page')).toBeInTheDocument();
    expect(screen.getByTestId('ui-version')).toHaveTextContent(`v${STUB_BUILD_INFO.version}`);
    expect(screen.queryByTestId('ui-version-update')).not.toBeInTheDocument();

    // Backend deploys a newer version; refreshing health detects drift and reveals ui-version-update.
    currentFleetVersion = '0.1.0.186.bbbbbbbbb';
    await user.click(screen.getByTestId('system-health-refresh'));
    expect(await screen.findByTestId('ui-version-update')).toHaveTextContent(
      'New version available — reload',
    );
    expect(screen.getByTestId('ui-version')).toHaveTextContent(`v${STUB_BUILD_INFO.version}`);
    unmount();

    // 2. Unreachable backend -> no false drift prompt.
    const errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    const downFetch = createAuthenticatedFetch(async () =>
      new Response('Bad Gateway', { status: 502 }),
    );
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/health'] })}
        queryClient={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
        apiOptions={{ fetch: downFetch }}
      />,
    );

    expect(await screen.findByTestId('system-health-unreachable')).toBeInTheDocument();
    await waitFor(() => {
      expect(errSpy).toHaveBeenCalled();
    });
    expect(screen.queryByTestId('ui-version-update')).not.toBeInTheDocument();
    expect(screen.getByTestId('ui-version')).toHaveTextContent(`v${STUB_BUILD_INFO.version}`);
  });
});
