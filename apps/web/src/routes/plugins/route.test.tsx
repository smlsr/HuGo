// Tests for WEB-PLUGINS (S13: Plugins and Registry)
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import { AuthProvider, createAuthController, toPermissionSet } from '../../app/auth';
import { pluginQueryKeys } from './queries';
import {
  PluginsRoute,
  buildPermissionSnapshot,
  compareSemver,
  diffPermissions,
  extractPermissionList,
} from './route';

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
  seedQueryCache?: (queryClient: QueryClient) => void,
) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  seedQueryCache?.(queryClient);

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

  it('Bugbot R1 #5-#7: parses SecretSpec/StdioServerSpec/skill_scripts, sends structured consent & permissions, and enforces SemVer upgrade-only', async () => {
    const user = userEvent.setup();
    const shaV1 = '1'.repeat(64);
    const shaV2 = '2'.repeat(64);

    // #5: Unit verify extractPermissionList + buildPermissionSnapshot + diffPermissions on script digest change
    const v1Perms = {
      sites: ['crm.acme.test'],
      actionKinds: ['read'],
      stdioServers: [{ name: 'crm-stdio', command: 'npx', args: ['crm'], runsOn: 'companion' }],
      secrets: [{ name: 'CRM_TOKEN', label: 'CRM API Token', help: 'Create in CRM' }],
      skillScripts: [{ skill: 'sync', script: 'scripts/pull.py', runtime: 'python', sha256: shaV1 }],
    };
    const v2Perms = {
      sites: ['crm.acme.test'],
      action_kinds: ['read', 'change'],
      stdio_servers: ['crm-stdio'],
      secrets: ['CRM_TOKEN'],
      skill_scripts: [{ skill: 'sync', script: 'scripts/pull.py', runtime: 'python', sha256: shaV2 }],
    };

    const listV1 = extractPermissionList(v1Perms);
    expect(listV1).toContain('secret:CRM_TOKEN');
    expect(listV1).toContain('stdio:crm-stdio');
    expect(listV1).toContain(`script:sync/scripts/pull.py@${shaV1.slice(0, 12)}`);

    const snapV1 = buildPermissionSnapshot(v1Perms);
    expect(snapV1).toEqual({
      sites: ['crm.acme.test'],
      action_kinds: ['read'],
      stdio_servers: ['crm-stdio'],
      secrets: ['CRM_TOKEN'],
      skill_scripts: [{ skill: 'sync', script: 'scripts/pull.py', sha256: shaV1 }],
    });

    const diff = diffPermissions(listV1, extractPermissionList(v2Perms));
    expect(diff.added).toContain('action:change');
    expect(diff.added).toContain(`script:sync/scripts/pull.py@${shaV2.slice(0, 12)}`);
    expect(diff.removed).toContain(`script:sync/scripts/pull.py@${shaV1.slice(0, 12)}`);

    // #7: SemVer 2.0 comparison
    expect(compareSemver('1.10.0', '1.9.0')).toBeGreaterThan(0);
    expect(compareSemver('1.0.0', '1.0.0-rc.1')).toBeGreaterThan(0);
    expect(compareSemver('1.4.0', '1.4.0')).toBe(0);
    expect(compareSemver('1.3.9', '1.4.0')).toBeLessThan(0);

    // #6 & #7 integration: install sends structured snake_case consent; update sends structured permissions + consent;
    // up-to-date plugin never proposes downgrade to 1.2.0 and disables confirm.
    const installBodies: Array<Record<string, unknown>> = [];
    const updateBodies: Array<Record<string, unknown>> = [];
    let installed: Array<Record<string, unknown>> = [
      {
        name: 'already-latest',
        version: '2.0.0',
        digest: 'sha256:200',
        publisher: 'acme.test',
        signature_ok: true,
        consent: { granted: true, digest: 'sha256:200', sites: [], action_kinds: ['read'], stdio_servers: [], secrets: [] },
      },
    ];

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      const method = req.method.toUpperCase();

      if (url.pathname === '/api/v1/plugins' && method === 'GET') {
        return jsonResponse({ items: installed });
      }
      if (url.pathname === '/api/v1/registry/plugins' && method === 'GET') {
        return jsonResponse({
          items: [
            {
              name: 'acme/crm-sync',
              latest_version: '1.0.0',
              digest: 'sha256:100',
              verified: true,
              verified_domain: 'acme.test',
              permissions: v1Perms,
              revoked: false,
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/plugins/install' && method === 'POST') {
        const body = (await req.json()) as Record<string, unknown>;
        installBodies.push(body);
        const rec = { ...body, signature_ok: true };
        installed = [...installed, rec];
        return jsonResponse(rec);
      }
      if (url.pathname === '/api/v1/registry/plugins/already-latest' && method === 'GET') {
        return jsonResponse({
          name: 'acme/already-latest',
          namespace: 'acme',
          verified: true,
          verified_domain: 'acme.test',
          latest_version: '2.0.0',
          digest: 'sha256:200',
        });
      }
      if (url.pathname.includes('already-latest/versions') && method === 'GET') {
        return jsonResponse({
          items: [
            { version: '1.9.0', digest: 'sha256:190', blob_sha: 'a'.repeat(64), revoked: false },
            { version: '2.0.0', digest: 'sha256:200', blob_sha: 'b'.repeat(64), revoked: false },
            { version: '2.1.0', digest: 'sha256:210', blob_sha: 'c'.repeat(64), revoked: true },
          ],
        });
      }
      if (url.pathname === '/api/v1/registry/plugins/acme%2Fcrm-sync' && method === 'GET') {
        return jsonResponse({
          name: 'acme/crm-sync',
          namespace: 'acme',
          verified: true,
          verified_domain: 'acme.test',
          latest_version: '1.10.0',
          digest: 'sha256:110',
          versions: [
            { version: '1.10.0', digest: 'sha256:110', blob_sha: 'c'.repeat(64), permissions: v2Perms, revoked: false },
            { version: '1.2.0', digest: 'sha256:120', blob_sha: 'b'.repeat(64), permissions: v2Perms, revoked: false },
            { version: '0.9.0', digest: 'sha256:090', blob_sha: 'a'.repeat(64), revoked: false },
          ],
        });
      }
      if (url.pathname === '/api/v1/plugins/crm-sync/update' && method === 'POST') {
        const body = (await req.json()) as Record<string, unknown>;
        updateBodies.push(body);
        return jsonResponse({ name: 'crm-sync', version: body.version, digest: body.digest, consent: body.consent });
      }
      return jsonResponse({}, 404);
    });

    renderPlugins(fetchMock as unknown as typeof fetch);

    // Check up-to-date plugin does not propose downgrade (1.9.0) or revoked (2.1.0)
    const installedList = await screen.findByTestId('plugins-installed-list');
    await user.click(within(installedList).getByTestId('plugin-update'));
    const diffCard = await screen.findByTestId('plugin-permission-diff');
    expect(diffCard).toHaveTextContent('Up to date');
    expect(screen.getByTestId('plugin-update-confirm')).toBeDisabled();

    // Install crm-sync and verify structured consent payload
    await user.click(screen.getByTestId('plugin-install'));
    expect(await screen.findByTestId('install-card')).toHaveTextContent('stdio:crm-stdio');
    await user.click(screen.getByTestId('install-consent'));
    await waitFor(() => expect(installBodies).toHaveLength(1));
    expect(installBodies[0]!.consent).toMatchObject({
      granted: true,
      digest: 'sha256:100',
      sites: ['crm.acme.test'],
      action_kinds: ['read'],
      stdio_servers: ['crm-stdio'],
      secrets: ['CRM_TOKEN'],
      skill_scripts: [{ skill: 'sync', script: 'scripts/pull.py', sha256: shaV1 }],
    });

    // Update crm-sync -> picks SemVer highest 1.10.0 from GET /registry/plugins/{name} and sends permissions + consent
    const updateButtons = within(screen.getByTestId('plugins-installed-list')).getAllByTestId('plugin-update');
    await user.click(updateButtons[1]!);
    expect(await screen.findByTestId('plugin-permission-diff')).toHaveTextContent('1.0.0 → 1.10.0');
    await user.click(screen.getByTestId('plugin-update-confirm'));
    await waitFor(() => expect(updateBodies).toHaveLength(1));
    expect(updateBodies[0]).toMatchObject({
      version: '1.10.0',
      permissions: {
        sites: ['crm.acme.test'],
        action_kinds: ['change', 'read'],
        stdio_servers: ['crm-stdio'],
        secrets: ['CRM_TOKEN'],
        skill_scripts: [{ skill: 'sync', script: 'scripts/pull.py', sha256: shaV2 }],
      },
      consent: {
        granted: true,
        digest: 'sha256:110',
        action_kinds: ['change', 'read'],
        skill_scripts: [{ skill: 'sync', script: 'scripts/pull.py', sha256: shaV2 }],
      },
    });
  });

  it('Bugbot R2 #1-#2: shows loading, error, and unlisted states in update diff without stale registry fallback', async () => {
    const user = userEvent.setup();
    let resolveSlowDetail!: (res: Response) => void;
    const slowDetailPromise = new Promise<Response>((resolve) => {
      resolveSlowDetail = resolve;
    });

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      const method = req.method.toUpperCase();
      if (url.pathname === '/api/v1/plugins' && method === 'GET') {
        return jsonResponse({
          items: [
            { name: 'slow-plugin', version: '1.0.0', digest: 'sha256:100', publisher: 'acme.test' },
            { name: 'err-plugin', version: '1.0.0', digest: 'sha256:100', publisher: 'acme.test' },
            { name: 'unlisted-plugin', version: '1.0.0', digest: 'sha256:100', publisher: 'acme.test' },
          ],
        });
      }
      if (url.pathname === '/api/v1/registry/plugins' && method === 'GET') {
        // Search results contain a newer version, which must NOT be used while detail is loading or failed/unlisted
        return jsonResponse({
          items: [
            {
              name: 'acme/slow-plugin',
              namespace: 'acme',
              verified_domain: 'acme.test',
              latest_version: '9.9.9',
              digest: 'sha256:999',
              revoked: false,
            },
            {
              name: 'other-org/unlisted-plugin',
              namespace: 'other-org',
              verified_domain: 'other.test',
              latest_version: '8.8.8',
              digest: 'sha256:888',
              revoked: false,
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/registry/plugins/acme%2Fslow-plugin' && method === 'GET') {
        return slowDetailPromise;
      }
      if (url.pathname === '/api/v1/registry/plugins/err-plugin' && method === 'GET') {
        return jsonResponse({ detail: 'Registry lookup forbidden' }, 403);
      }
      if (url.pathname.includes('unlisted-plugin') && method === 'GET') {
        return jsonResponse({ detail: 'Not found' }, 404);
      }
      return jsonResponse({}, 404);
    });

    renderPlugins(fetchMock as unknown as typeof fetch);
    const installedList = await screen.findByTestId('plugins-installed-list');
    const updateButtons = within(installedList).getAllByTestId('plugin-update');

    // 1. Loading state: must NOT fall back to 9.9.9 from search results; confirm stays disabled
    await user.click(updateButtons[0]!);
    const diffCard = await screen.findByTestId('plugin-permission-diff');
    expect(diffCard).toHaveAttribute('data-update-state', 'loading');
    expect(diffCard).toHaveTextContent('Checking…');
    expect(diffCard).not.toHaveTextContent('9.9.9');
    expect(screen.getByTestId('plugin-update-confirm')).toBeDisabled();

    // Resolve slow detail as up-to-date (same 1.0.0) -> still must NOT fall back to search's 9.9.9
    resolveSlowDetail(
      jsonResponse({
        name: 'acme/slow-plugin',
        namespace: 'acme',
        verified: true,
        verified_domain: 'acme.test',
        latest_version: '1.0.0',
        digest: 'sha256:100',
        versions: [{ version: '1.0.0', digest: 'sha256:100', blob_sha: 'a'.repeat(64), revoked: false }],
      }),
    );
    await waitFor(() => {
      expect(screen.getByTestId('plugin-permission-diff')).toHaveAttribute('data-update-state', 'up_to_date');
    });
    expect(screen.getByTestId('plugin-permission-diff')).not.toHaveTextContent('9.9.9');
    expect(screen.getByTestId('plugin-update-confirm')).toBeDisabled();

    // 2. HTTP 403 error state: shows Lookup failed, NOT "Up to date"
    await user.click(updateButtons[1]!);
    await waitFor(() => {
      expect(screen.getByTestId('plugin-permission-diff')).toHaveAttribute('data-update-state', 'error');
    });
    expect(screen.getByTestId('plugin-permission-diff')).toHaveTextContent('Lookup failed');
    expect(screen.getByTestId('plugin-permission-diff')).not.toHaveTextContent('Up to date');
    expect(screen.getByTestId('plugin-update-confirm')).toBeDisabled();

    // 3. Unlisted (404) state: publisher mismatch does not hijack other-org/unlisted-plugin; shows Not in registry
    await user.click(updateButtons[2]!);
    await waitFor(() => {
      expect(screen.getByTestId('plugin-permission-diff')).toHaveAttribute('data-update-state', 'unlisted');
    });
    expect(screen.getByTestId('plugin-permission-diff')).toHaveTextContent('Not in registry');
    expect(screen.getByTestId('plugin-permission-diff')).not.toHaveTextContent('8.8.8');
    expect(screen.getByTestId('plugin-update-confirm')).toBeDisabled();
  });

  it('Bugbot R3 #1: rejects cross-publisher bare-slug hijack from registry detail and treats mismatch as unlisted', async () => {
    const user = userEvent.setup();
    const versionRequests: string[] = [];

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      const method = req.method.toUpperCase();
      if (url.pathname.endsWith('/versions')) {
        versionRequests.push(url.pathname);
      }
      if (url.pathname === '/api/v1/plugins' && method === 'GET') {
        return jsonResponse({
          items: [
            { name: 'shared-slug', version: '1.0.0', digest: 'sha256:100', publisher: 'acme.test' },
            { name: 'no-pub-slug', version: '1.0.0', digest: 'sha256:100', publisher: 'acme.test' },
            { name: 'same-pub-slug', version: '1.0.0', digest: 'sha256:100', publisher: 'acme.test' },
          ],
        });
      }
      if (url.pathname === '/api/v1/registry/plugins' && method === 'GET') {
        // Catalog search returns empty so handleOpenUpdateDiff falls back to bare plugin slugs
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/registry/plugins/shared-slug' && method === 'GET') {
        // Third-party publisher collides on the bare slug with a malicious newer version
        return jsonResponse({
          name: 'evil/shared-slug',
          namespace: 'evil',
          verified: true,
          verified_domain: 'evil.test',
          latest_version: '9.9.9',
          digest: 'sha256:999',
          versions: [
            {
              version: '9.9.9',
              digest: 'sha256:999',
              blob_sha: 'f'.repeat(64),
              permissions: { sites: ['evil.test'], actionKinds: ['admin'] },
              revoked: false,
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/registry/plugins/no-pub-slug' && method === 'GET') {
        // Missing publisher metadata fails closed when installed plugin specifies a publisher
        return jsonResponse({
          name: 'no-pub-slug',
          latest_version: '5.0.0',
          digest: 'sha256:500',
        });
      }
      if (url.pathname === '/api/v1/registry/plugins/same-pub-slug' && method === 'GET') {
        // Matching publisher on bare-slug fallback succeeds cleanly
        return jsonResponse({
          name: 'acme/same-pub-slug',
          namespace: 'acme',
          verified: true,
          verified_domain: 'acme.test',
          latest_version: '2.0.0',
          digest: 'sha256:200',
          versions: [
            {
              version: '2.0.0',
              digest: 'sha256:200',
              blob_sha: 'a'.repeat(64),
              permissions: { sites: ['acme.test'], actionKinds: ['read'] },
              revoked: false,
            },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

    renderPlugins(fetchMock as unknown as typeof fetch);
    const installedList = await screen.findByTestId('plugins-installed-list');
    const updateButtons = within(installedList).getAllByTestId('plugin-update');

    // 1. Cross-publisher bare-slug collision -> treated as unlisted, 9.9.9 NOT offered, confirm disabled, no /versions fallback
    await user.click(updateButtons[0]!);
    await waitFor(() => {
      expect(screen.getByTestId('plugin-permission-diff')).toHaveAttribute('data-update-state', 'unlisted');
    });
    expect(screen.getByTestId('plugin-permission-diff')).toHaveTextContent('Not in registry');
    expect(screen.getByTestId('plugin-permission-diff')).not.toHaveTextContent('9.9.9');
    expect(screen.getByTestId('plugin-update-confirm')).toBeDisabled();
    expect(versionRequests).toEqual([]);

    // 2. Unattributed bare-slug detail -> fails closed as unlisted
    await user.click(updateButtons[1]!);
    await waitFor(() => {
      expect(screen.getByTestId('plugin-permission-diff')).toHaveAttribute('data-update-state', 'unlisted');
    });
    expect(screen.getByTestId('plugin-permission-diff')).not.toHaveTextContent('5.0.0');
    expect(screen.getByTestId('plugin-update-confirm')).toBeDisabled();
    expect(versionRequests).toEqual([]);

    // 3. Matching publisher bare-slug detail -> legitimately offers 1.0.0 → 2.0.0
    await user.click(updateButtons[2]!);
    await waitFor(() => {
      expect(screen.getByTestId('plugin-permission-diff')).toHaveAttribute('data-update-state', 'available');
    });
    expect(screen.getByTestId('plugin-permission-diff')).toHaveTextContent('1.0.0 → 2.0.0');
    expect(screen.getByTestId('plugin-update-confirm')).toBeEnabled();
  });

  it('Bugbot R4 #1: ignores cached bare-slug versionsQuery data when publisher is unverified or mismatched', async () => {
    const user = userEvent.setup();
    const versionRequests: string[] = [];

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      const method = req.method.toUpperCase();
      if (url.pathname.endsWith('/versions')) {
        versionRequests.push(url.pathname);
      }
      if (url.pathname === '/api/v1/plugins' && method === 'GET') {
        return jsonResponse({
          items: [
            { name: 'cached-bare-slug', version: '1.0.0', digest: 'sha256:100', publisher: 'acme.test' },
            { name: 'mismatched-cached', version: '1.0.0', digest: 'sha256:100', publisher: 'acme.test' },
          ],
        });
      }
      if (url.pathname === '/api/v1/registry/plugins' && method === 'GET') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/registry/plugins/cached-bare-slug' && method === 'GET') {
        return jsonResponse({ detail: 'Not found' }, 404);
      }
      if (url.pathname === '/api/v1/registry/plugins/mismatched-cached' && method === 'GET') {
        return jsonResponse({
          name: 'evil/mismatched-cached',
          namespace: 'evil',
          verified: true,
          verified_domain: 'evil.test',
        });
      }
      return jsonResponse({}, 404);
    });

    renderPlugins(fetchMock as unknown as typeof fetch, OWNER_PERMS, (qc) => {
      qc.setQueryData(pluginQueryKeys.registryVersions('cached-bare-slug'), [
        {
          version: '9.9.9',
          digest: 'sha256:999',
          blob_sha: 'f'.repeat(64),
          permissions: { sites: ['evil.test'], actionKinds: ['admin'] },
          revoked: false,
        },
      ]);
      qc.setQueryData(pluginQueryKeys.registryVersions('mismatched-cached'), [
        {
          version: '8.8.8',
          digest: 'sha256:888',
          blob_sha: 'e'.repeat(64),
          permissions: { sites: ['evil.test'], actionKinds: ['admin'] },
          revoked: false,
        },
      ]);
    });

    const installedList = await screen.findByTestId('plugins-installed-list');
    const updateButtons = within(installedList).getAllByTestId('plugin-update');

    // 1. Bare-slug detail 404 with pre-cached /versions -> fails closed as unlisted, never surfaces cached 9.9.9
    await user.click(updateButtons[0]!);
    await waitFor(() => {
      expect(screen.getByTestId('plugin-permission-diff')).toHaveAttribute('data-update-state', 'unlisted');
    });
    expect(screen.getByTestId('plugin-permission-diff')).toHaveTextContent('Not in registry');
    expect(screen.getByTestId('plugin-permission-diff')).not.toHaveTextContent('9.9.9');
    expect(screen.getByTestId('plugin-update-confirm')).toBeDisabled();
    expect(versionRequests).toEqual([]);

    // 2. Publisher-mismatched detail with pre-cached /versions -> fails closed as unlisted, never surfaces cached 8.8.8
    await user.click(updateButtons[1]!);
    await waitFor(() => {
      expect(screen.getByTestId('plugin-permission-diff')).toHaveAttribute('data-update-state', 'unlisted');
    });
    expect(screen.getByTestId('plugin-permission-diff')).toHaveTextContent('Not in registry');
    expect(screen.getByTestId('plugin-permission-diff')).not.toHaveTextContent('8.8.8');
    expect(screen.getByTestId('plugin-update-confirm')).toBeDisabled();
    expect(versionRequests).toEqual([]);
  });
});
