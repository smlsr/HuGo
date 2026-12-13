// Tests for WEB-PLUGINS (S13: Plugins and Registry)
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import { AuthProvider, createAuthController, toPermissionSet } from '../../app/auth';
import { PluginsRoute } from './route';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json' },
  });
}

const OWNER_PERMS = [
  { obj: 'plugin', act: 'read' },
  { obj: 'plugin', act: 'admin' },
  { obj: 'registry', act: 'read' },
];

const VIEWER_PERMS = [
  { obj: 'plugin', act: 'read' },
  { obj: 'registry', act: 'read' },
];

function renderPlugins(
  fetchImpl: typeof fetch,
  permissions: Array<{ obj: string; act: string }> = OWNER_PERMS,
) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });

  const { client, tokenStore } = createHugoApiClient({
    baseUrl: 'https://hugo.localtest.me',
    fetch: fetchImpl,
    allowCookieRefresh: false,
  });

  const authController = createAuthController({
    apiClient: client,
    tokenStore,
    initialState: {
      status: 'authenticated',
      user: {
        id: 'usr_owner',
        email: 'owner@acme.test',
        accountId: 'acc_acme',
      },
      permissions: toPermissionSet(permissions),
      permissionsLoaded: true,
    },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider client={client}>
        <AuthProvider controller={authController}>
          <PluginsRoute />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('WEB-PLUGINS S13 Plugins and Registry', () => {
  it('AC1 & AC4 & AC6: exercises registry-search, plugin-install, install-consent, plugin-update (permission diff), and plugin-remove', async () => {
    const user = userEvent.setup();
    const idempotencyKeys: string[] = [];

    let installed: Array<Record<string, unknown>> = [];
    const registryCatalog: Array<Record<string, unknown>> = [
      {
        name: 'acme/acme-crm',
        namespace: 'acme',
        description: 'Acme CRM connector with verified publisher key.',
        listing: 'featured',
        verified: true,
        verified_domain: 'acme.test',
        latest_version: '1.4.0',
        digest: 'sha256:1400000000000000000000000000000000000000000000000000000000000000',
        signature: 'ed25519sig',
        permissions: {
          actionKinds: ['read', 'change'],
          sites: ['hugo.localtest.me'],
          secrets: ['ACME_API_KEY'],
        },
        revoked: false,
      },
      {
        name: 'community/notes-sync',
        namespace: 'community',
        description: 'Sync markdown notes.',
        listing: 'community',
        verified: false,
        latest_version: '0.9.0',
        digest: 'sha256:0900000000000000000000000000000000000000000000000000000000000000',
        revoked: false,
      },
    ];

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      const method = req.method.toUpperCase();
      const idem = req.headers.get('Idempotency-Key');
      if (idem) idempotencyKeys.push(idem);

      if (url.pathname === '/api/v1/plugins' && method === 'GET') {
        return jsonResponse({ items: installed });
      }
      if (url.pathname === '/api/v1/registry/plugins' && method === 'GET') {
        const q = (url.searchParams.get('q') ?? '').toLowerCase();
        const items = q
          ? registryCatalog.filter((p) => String(p.name).toLowerCase().includes(q))
          : registryCatalog;
        return jsonResponse({ items });
      }
      if (url.pathname === '/api/v1/plugins/install' && method === 'POST') {
        const body = (await req.json()) as Record<string, unknown>;
        const record = {
          name: body.name,
          version: body.version,
          digest: body.digest,
          publisher: body.publisher,
          signature_ok: true,
          consent: body.consent,
          installed_at: '2026-12-12T00:00:00Z',
        };
        installed = [...installed, record];
        return jsonResponse(record);
      }
      if (url.pathname.includes('/versions') && method === 'GET') {
        return jsonResponse({
          items: [
            {
              version: '1.5.0',
              digest: 'sha256:1500000000000000000000000000000000000000000000000000000000000000',
              blob_sha: 'a'.repeat(64),
              permissions: {
                actionKinds: ['read', 'change', 'send'],
                sites: ['hugo.localtest.me'],
                secrets: ['ACME_API_KEY'],
              },
              price_micros: 0,
              revoked: false,
              published_at: '2026-12-12T01:00:00Z',
            },
            {
              version: '1.3.0',
              digest: 'sha256:1300000000000000000000000000000000000000000000000000000000000000',
              blob_sha: 'b'.repeat(64),
              price_micros: 0,
              revoked: true,
              published_at: '2026-11-01T00:00:00Z',
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/plugins/acme-crm/update' && method === 'POST') {
        const body = (await req.json()) as Record<string, unknown>;
        installed = installed.map((p) =>
          p.name === 'acme-crm'
            ? { ...p, version: body.version, digest: body.digest, consent: body.consent }
            : p,
        );
        return jsonResponse(installed[0]);
      }
      if (url.pathname === '/api/v1/plugins/acme-crm' && method === 'DELETE') {
        installed = installed.filter((p) => p.name !== 'acme-crm');
        return new Response(null, { status: 204 });
      }
      return jsonResponse({}, 404);
    });

    renderPlugins(fetchMock as unknown as typeof fetch);

    expect(await screen.findByTestId('screen-plugins')).toBeInTheDocument();
    expect(await screen.findByText('acme/acme-crm@1.4.0')).toBeInTheDocument();
    expect(screen.getByText('community/notes-sync@0.9.0')).toBeInTheDocument();

    // 1. registry-search filters results
    await user.type(screen.getByTestId('registry-search-input'), 'acme-crm');
    await user.click(screen.getByTestId('registry-search'));
    await waitFor(() => {
      expect(screen.queryByText('community/notes-sync@0.9.0')).not.toBeInTheDocument();
    });
    expect(screen.getByText('acme/acme-crm@1.4.0')).toBeInTheDocument();

    // 2. plugin-install opens InstallCard consent card
    await user.click(screen.getByTestId('plugin-install'));
    expect(await screen.findByTestId('install-card')).toBeInTheDocument();
    expect(screen.getByTestId('install-card')).toHaveTextContent('secret:ACME_API_KEY');

    // 3. install-consent installs plugin into installed list
    await user.click(screen.getByTestId('install-consent'));
    const installedList = await screen.findByTestId('plugins-installed-list');
    expect(await within(installedList).findByText('acme-crm@1.4.0')).toBeInTheDocument();

    // 4. plugin-update opens permission diff highlighting newly added permission (+ action:send)
    await user.click(within(installedList).getByTestId('plugin-update'));
    const diffCard = await screen.findByTestId('plugin-permission-diff');
    expect(await within(diffCard).findByText('+ action:send')).toBeInTheDocument();
    await user.click(screen.getByTestId('plugin-update-confirm'));
    expect(await within(installedList).findByText('acme-crm@1.5.0')).toBeInTheDocument();

    // 5. plugin-remove uninstalls the plugin
    await user.click(within(installedList).getByTestId('plugin-remove'));
    await waitFor(() => {
      expect(within(installedList).queryByText('acme-crm@1.5.0')).not.toBeInTheDocument();
    });

    expect(idempotencyKeys.length).toBeGreaterThanOrEqual(3);
  });

  it('AC2: hides install, update, and remove controls when getMyPermissions omits plugin:admin', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/plugins') {
        return jsonResponse({
          items: [
            {
              name: 'acme-crm',
              version: '1.4.0',
              digest: 'sha256:140',
              publisher: 'acme.test',
              signature_ok: true,
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/registry/plugins') {
        return jsonResponse({
          items: [
            {
              name: 'acme/other-plugin',
              latest_version: '1.0.0',
              verified: true,
              revoked: false,
            },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

    renderPlugins(fetchMock as unknown as typeof fetch, VIEWER_PERMS);

    expect(await screen.findByText('acme-crm@1.4.0')).toBeInTheDocument();
    expect(screen.getByTestId('registry-search')).toBeInTheDocument();
    expect(screen.queryByTestId('plugin-install')).not.toBeInTheDocument();
    expect(screen.queryByTestId('plugin-update')).not.toBeInTheDocument();
    expect(screen.queryByTestId('plugin-remove')).not.toBeInTheDocument();
  });

  it('AC3: renders empty, 403 error with Retry, and 503 offline states cleanly', async () => {
    const emptyFetch = vi.fn(async () => jsonResponse({ items: [] }));
    const emptyView = renderPlugins(emptyFetch as unknown as typeof fetch);
    await waitFor(() => {
      expect(emptyView.container.querySelector('[data-state="empty"]')).not.toBeNull();
    });
    cleanup();

    let attempts = 0;
    const errorFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/plugins') {
        attempts += 1;
        return jsonResponse({ detail: 'Forbidden: plugin:read missing.' }, 403);
      }
      return jsonResponse({ items: [] });
    });
    const user = userEvent.setup();
    const errView = renderPlugins(errorFetch as unknown as typeof fetch);
    await waitFor(() => {
      expect(errView.container.querySelector('[data-state="error"]')).not.toBeNull();
    });
    await user.click(screen.getByTestId('plugins-retry'));
    await waitFor(() => expect(attempts).toBeGreaterThanOrEqual(2));
    cleanup();

    const offlineFetch = vi.fn(async () =>
      jsonResponse({ code: 'bot_offline', detail: 'Offline.' }, 503),
    );
    const offlineView = renderPlugins(offlineFetch as unknown as typeof fetch);
    await waitFor(() => {
      expect(offlineView.container.querySelector('[data-state="offline"]')).not.toBeNull();
    });
  });
});
