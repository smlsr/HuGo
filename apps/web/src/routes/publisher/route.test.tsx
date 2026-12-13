import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiClientProvider, createHugoApiClient, createMemoryTokenStore } from '../../app/api';
import { AuthProvider, createAuthController, type AuthUser } from '../../app/auth';
import { PublisherRoute } from './route';

const OWNER_USER: AuthUser = {
  id: '01J00000000000000000ACME01',
  email: 'owner@acme.test',
  name: 'Acme Owner',
  accountId: '01J0000000000000000000ACME',
};

const GLOBEX_USER: AuthUser = {
  id: '01J00000000000000000GLBX01',
  email: 'owner@globex.test',
  name: 'Globex Owner',
  accountId: '01J00000000000000000GLOBEX',
};

function renderPublisherRoute(options: {
  fetch: typeof globalThis.fetch;
  permissions: readonly string[];
  permissionsLoaded?: boolean;
  user?: AuthUser;
  queryClient?: QueryClient;
}) {
  const queryClient =
    options.queryClient ??
    new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
  const bundle = createHugoApiClient({ fetch: options.fetch });
  const auth = createAuthController({
    apiClient: bundle.client,
    tokenStore: createMemoryTokenStore(),
    initialState: {
      status: 'authenticated',
      user: options.user ?? OWNER_USER,
      permissions: new Set(options.permissions),
      permissionsLoaded: options.permissionsLoaded ?? true,
    },
  });

  return {
    queryClient,
    ...render(
      <QueryClientProvider client={queryClient}>
        <ApiClientProvider bundle={bundle}>
          <AuthProvider controller={auth}>
            <PublisherRoute />
          </AuthProvider>
        </ApiClientProvider>
      </QueryClientProvider>,
    ),
  };
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
});

describe('WEB-PUBLISHER (S28 /portal/publisher)', () => {
  it('AC1: claims a publisher namespace via publisher-claim, persists pending DNS TXT challenge across /me refetch (including already-verified publisher switching domain), and supports verify_domain: true', async () => {
    const user = userEvent.setup();
    let storedPublisher: Record<string, unknown> | null = null;
    let claimKey = '';
    let lastVerifyDomainFlag: unknown = undefined;

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/registry/publishers/me' && input.method === 'GET') {
        if (!storedPublisher) {
          return new Response(
            JSON.stringify({ status: 404, code: 'not_found', detail: 'No publisher claimed' }),
            { status: 404, headers: { 'Content-Type': 'application/problem+json' } },
          );
        }
        // Matches backend GetMyPublisher: omits pending verification_txt_* fields!
        return new Response(JSON.stringify(storedPublisher), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/registry/publishers' && input.method === 'POST') {
        claimKey = input.headers.get('Idempotency-Key') ?? '';
        const body = (await input.json()) as {
          namespace: string;
          domain?: string;
          verify_domain?: boolean;
        };
        lastVerifyDomainFlag = body.verify_domain;
        if (body.verify_domain) {
          storedPublisher = {
            publisher_id: '01J0SEED000000000000PVB001',
            namespace: body.namespace,
            verified: true,
            verified_domain: body.domain ?? 'acme.test',
            keys: [],
          };
          return new Response(JSON.stringify(storedPublisher), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        // Preserve already-verified state when switching to a new domain (matches backend).
        const alreadyVerified = Boolean(storedPublisher?.verified);
        storedPublisher = {
          publisher_id: '01J0SEED000000000000PVB001',
          namespace: body.namespace,
          verified: alreadyVerified,
          ...(storedPublisher?.verified_domain
            ? { verified_domain: storedPublisher.verified_domain }
            : {}),
          keys: [],
        };
        return new Response(
          JSON.stringify({
            ...storedPublisher,
            verification_domain: body.domain ?? 'acme.test',
            verification_txt_host: `_hugo-publisher.${body.domain ?? 'acme.test'}`,
            verification_txt_value: `hugo-publisher-verify=${body.domain ?? 'acme.test'}`,
          }),
          {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          },
        );
      }
      if (url.pathname === '/api/v1/registry/plugins' && input.method === 'GET') {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    renderPublisherRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['registry:read', 'registry:write', 'registry:admin'],
    });

    expect(await screen.findByText('No publisher namespace claimed yet')).toBeInTheDocument();

    await user.type(screen.getByTestId('publisher-namespace-input'), 'acme');
    await user.type(screen.getByTestId('publisher-domain-input'), 'acme.test');
    await user.click(screen.getByTestId('publisher-claim'));

    const profileCard = await screen.findByTestId('publisher-profile-card');
    expect(profileCard).toHaveTextContent('acme');
    expect(profileCard).toHaveTextContent('Verification pending');

    // DNS TXT challenge persists even though GET /publishers/me omits verification_txt_*.
    const challenge = await screen.findByTestId('publisher-dns-challenge');
    expect(challenge).toHaveTextContent('_hugo-publisher.acme.test');
    expect(challenge).toHaveTextContent('hugo-publisher-verify=acme.test');
    expect(claimKey).toMatch(/^publisher-claim-/);

    // Clicking "Verify DNS TXT now" sends verify_domain: true and clears pending challenge once verified.
    await user.click(screen.getByTestId('publisher-verify-now'));
    await waitFor(() => {
      expect(screen.queryByTestId('publisher-dns-challenge')).not.toBeInTheDocument();
    });
    expect(lastVerifyDomainFlag).toBe(true);
    expect(screen.getByTestId('publisher-profile-card')).toHaveTextContent('Verified');

    // Already-verified publisher requesting a NEW domain still displays the new pending DNS TXT challenge!
    const domainInput = screen.getByTestId('publisher-domain-input');
    await user.clear(domainInput);
    await user.type(domainInput, 'new.acme.test');
    await user.click(screen.getByTestId('publisher-claim'));

    const nextChallenge = await screen.findByTestId('publisher-dns-challenge');
    expect(nextChallenge).toHaveTextContent('_hugo-publisher.new.acme.test');
    expect(nextChallenge).toHaveTextContent('hugo-publisher-verify=new.acme.test');
  });

  it('AC2: adds a multi-line PEM Ed25519 signing key via publisher-key-add textarea preserving newlines and lists its fingerprint', async () => {
    const user = userEvent.setup();
    const keys = [
      {
        id: '01J0SEED000000000000PKY001',
        publisher_id: '01J0SEED000000000000PVB001',
        public_key: 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=',
        fingerprint: 'sha256:seedfingerprint001',
        revoked: false,
      },
    ];
    let addKeyIdem = '';
    let submittedPublicKey = '';

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/registry/publishers/me') {
        return new Response(
          JSON.stringify({
            publisher_id: '01J0SEED000000000000PVB001',
            namespace: 'acme',
            verified: true,
            verified_domain: 'acme.test',
            keys,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (
        url.pathname === '/api/v1/registry/publishers/01J0SEED000000000000PVB001/keys' &&
        input.method === 'POST'
      ) {
        addKeyIdem = input.headers.get('Idempotency-Key') ?? '';
        const body = (await input.json()) as { public_key: string };
        submittedPublicKey = body.public_key;
        const nextKey = {
          id: '01J0SEED000000000000PKY002',
          publisher_id: '01J0SEED000000000000PVB001',
          public_key: 'BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=',
          fingerprint: 'sha256:newfingerprint002',
          revoked: false,
        };
        keys.push(nextKey);
        return new Response(
          JSON.stringify({ publisher_id: '01J0SEED000000000000PVB001', key: nextKey }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/registry/plugins') {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    renderPublisherRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['registry:read', 'registry:write', 'registry:admin'],
    });

    expect(await screen.findByText('sha256:seedfingerprint001')).toBeInTheDocument();

    const keyInput = screen.getByTestId('publisher-key-input');
    expect(keyInput.tagName).toBe('TEXTAREA');
    expect(keyInput.getAttribute('placeholder') ?? '').not.toContain('base64:');
    expect(
      screen.getByTestId('publish-signature-input').getAttribute('placeholder') ?? '',
    ).not.toContain('base64:');

    const pemKey = [
      '-----BEGIN PUBLIC KEY-----',
      'MCowBQYDK2VwAyEAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA==',
      '-----END PUBLIC KEY-----',
    ].join('\n');
    await user.type(keyInput, pemKey);
    await user.click(screen.getByTestId('publisher-key-add'));

    expect(await screen.findByText('sha256:newfingerprint002')).toBeInTheDocument();
    expect(submittedPublicKey).toBe(pemKey);
    expect(addKeyIdem).toMatch(/^publisher-key-/);
  });

  it('AC3: paginates plugins/versions with next_cursor, sorts versions by SemVer descending (1.10.0 > 1.9.0, 2.0.0 > 2.0.0-alpha.1), publishes via publish-upload, and guards concurrent version-revoke clicks', async () => {
    const user = userEvent.setup();
    // Server returns versions in lexicographic string order where 1.10.0 precedes 1.9.0.
    const versionsPage1 = [
      {
        name: 'acme/acme-crm',
        version: '1.10.0',
        digest: 'sha256:1010aaaa',
        revoked: false,
      },
      {
        name: 'acme/acme-crm',
        version: '1.9.0',
        digest: 'sha256:0909bbbb',
        revoked: false,
      },
    ];
    const versionsPage2 = [
      {
        name: 'acme/acme-crm',
        version: '2.0.0-alpha.1',
        digest: 'sha256:2000a1a1',
        revoked: false,
      },
    ];
    let publishKey = '';
    let revokeKey = '';
    let resolveRevoke!: (res: Response) => void;
    let revokeCalls = 0;

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/registry/publishers/me') {
        return new Response(
          JSON.stringify({
            publisher_id: '01J0SEED000000000000PVB001',
            namespace: 'acme',
            verified: true,
            keys: [],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/registry/plugins' && input.method === 'GET') {
        expect(url.searchParams.get('limit')).toBe('200');
        const cursor = url.searchParams.get('cursor');
        if (!cursor) {
          return new Response(
            JSON.stringify({
              items: [
                {
                  name: 'acme/acme-crm',
                  namespace: 'acme',
                  description: 'Acme CRM tools',
                  listing: 'community',
                  latest_version: '2.0.0-alpha.1',
                },
              ],
              next_cursor: 'plug-cur-2',
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        return new Response(
          JSON.stringify({
            items: [
              {
                name: 'acme/acme-billing',
                namespace: 'acme',
                description: 'Page 2 plugin (404 versions treated as empty)',
                listing: 'private',
                latest_version: '0.9.0',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (
        decodeURIComponent(url.pathname) === '/api/v1/registry/plugins/acme/acme-crm/versions' &&
        input.method === 'GET'
      ) {
        expect(url.searchParams.get('limit')).toBe('200');
        const cursor = url.searchParams.get('cursor');
        if (!cursor) {
          return new Response(
            JSON.stringify({ items: versionsPage1, next_cursor: 'ver-cur-2' }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        return new Response(JSON.stringify({ items: versionsPage2 }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (
        decodeURIComponent(url.pathname) ===
          '/api/v1/registry/plugins/acme/acme-billing/versions' &&
        input.method === 'GET'
      ) {
        // Plugin deleted between search and versions call -> 404 treated as no versions.
        return new Response(JSON.stringify({ status: 404, detail: 'plugin not found' }), {
          status: 404,
          headers: { 'Content-Type': 'application/problem+json' },
        });
      }
      if (url.pathname === '/api/v1/registry/publish' && input.method === 'POST') {
        publishKey = input.headers.get('Idempotency-Key') ?? '';
        const newVer = {
          name: 'acme/acme-crm',
          version: '2.0.0',
          digest: 'sha256:9999aaaa',
          revoked: false,
        };
        versionsPage2.push(newVer);
        return new Response(JSON.stringify(newVer), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (
        decodeURIComponent(url.pathname) ===
          '/api/v1/registry/plugins/acme/acme-crm/versions/2.0.0/revoke' &&
        input.method === 'POST'
      ) {
        revokeCalls += 1;
        revokeKey = input.headers.get('Idempotency-Key') ?? '';
        versionsPage2[1]!.revoked = true;
        return new Promise<Response>((resolve) => {
          resolveRevoke = resolve;
        });
      }
      return new Response('{}', { status: 404 });
    });

    renderPublisherRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['registry:read', 'registry:write', 'registry:admin'],
    });

    // Both page 1 and page 2 plugins render (billing 404 versions shows empty notice without page error).
    expect(await screen.findByText('acme/acme-billing')).toBeInTheDocument();
    expect(screen.getByText('No published versions listed yet.')).toBeInTheDocument();

    // Versions are sorted by SemVer descending: 2.0.0-alpha.1, 1.10.0, 1.9.0.
    const initialOrder = screen
      .getAllByTestId('publisher-version-row')
      .map((row) => row.getAttribute('data-version'));
    expect(initialOrder).toEqual(['2.0.0-alpha.1', '1.10.0', '1.9.0']);

    // Publish 2.0.0 -> sorts ABOVE 2.0.0-alpha.1 per SemVer 2.0.0.
    await user.type(screen.getByTestId('publish-bundle-input'), 'ZHVtbXktYnVuZGxl');
    await user.type(
      screen.getByTestId('publish-signature-input'),
      'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA==',
    );
    await user.click(screen.getByTestId('publish-upload'));

    expect(await screen.findByText('v2.0.0')).toBeInTheDocument();
    const afterPublishOrder = screen
      .getAllByTestId('publisher-version-row')
      .map((row) => row.getAttribute('data-version'));
    expect(afterPublishOrder).toEqual(['2.0.0', '2.0.0-alpha.1', '1.10.0', '1.9.0']);
    expect(publishKey).toMatch(/^publish-plugin-/);

    // Revoke top version (2.0.0): ALL revoke buttons disable while revocation is in flight.
    const revokeBtns = screen.getAllByTestId('version-revoke');
    expect(revokeBtns.length).toBeGreaterThanOrEqual(4);
    await user.click(revokeBtns[0]!);
    await waitFor(() => {
      expect(resolveRevoke).toBeTypeOf('function');
    });
    for (const btn of revokeBtns) {
      expect(btn).toBeDisabled();
    }
    expect(revokeCalls).toBe(1);

    act(() => {
      resolveRevoke(
        new Response(JSON.stringify({ ...versionsPage2[1], reason: 'Security fix' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      );
    });

    await waitFor(() => {
      const firstRow = screen.getAllByTestId('publisher-version-row')[0]!;
      expect(within(firstRow).getByRole('status')).toHaveTextContent('Revoked');
    });
    expect(revokeKey).toMatch(/^version-revoke-/);
  });

  it('AC-BUGBOT-RESILIENCE: throws on plugins/versions HTTP errors, isolates tenant query cache on account switch, and renders offline immediately when mounted offline', async () => {
    // 1. Plugins endpoint HTTP failure surfaces error state rather than empty plugin list.
    const pluginsErrFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/registry/publishers/me') {
        return new Response(
          JSON.stringify({
            publisher_id: '01J0SEED000000000000PVB001',
            namespace: 'acme',
            verified: true,
            keys: [],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/registry/plugins') {
        return new Response(
          JSON.stringify({ status: 503, detail: 'Registry index unavailable' }),
          { status: 503, headers: { 'Content-Type': 'application/problem+json' } },
        );
      }
      return new Response('{}', { status: 404 });
    });

    const errRender = renderPublisherRoute({
      fetch: pluginsErrFetch as unknown as typeof globalThis.fetch,
      permissions: ['registry:read'],
    });
    expect(await screen.findByTestId('publisher-retry')).toBeInTheDocument();
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    errRender.unmount();

    // 2. Tenant isolation on shared QueryClient: switching from acme to globex never leaks acme data.
    const sharedQueryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    let currentNamespace = 'acme';
    const tenantFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/registry/publishers/me') {
        return new Response(
          JSON.stringify({
            publisher_id: `pub-${currentNamespace}`,
            namespace: currentNamespace,
            verified: true,
            keys: [],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/registry/plugins') {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    const acmeRender = renderPublisherRoute({
      fetch: tenantFetch as unknown as typeof globalThis.fetch,
      permissions: ['registry:read'],
      user: OWNER_USER,
      queryClient: sharedQueryClient,
    });
    expect(await screen.findByTestId('publisher-profile-card')).toHaveTextContent('acme');
    acmeRender.unmount();

    currentNamespace = 'globex';
    const globexRender = renderPublisherRoute({
      fetch: tenantFetch as unknown as typeof globalThis.fetch,
      permissions: ['registry:read'],
      user: GLOBEX_USER,
      queryClient: sharedQueryClient,
    });
    expect(await screen.findByTestId('publisher-profile-card')).toHaveTextContent('globex');
    expect(screen.getByTestId('publisher-profile-card')).not.toHaveTextContent('acme');
    globexRender.unmount();

    // 3. Mounting while already offline renders offline state immediately even if getMyPermissions is still pending.
    Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
    renderPublisherRoute({
      fetch: vi.fn(
        () => new Promise<Response>(() => undefined),
      ) as unknown as typeof globalThis.fetch,
      permissions: [],
      permissionsLoaded: false,
    });
    expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
  });

  it('AC4: enforces getMyPermissions gating for read-only viewer and AC6: supports loading, 403 error+retry, ready, and offline states', async () => {
    const user = userEvent.setup();
    let resolveFirst!: (res: Response) => void;
    let calls = 0;

    const flakyFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/registry/publishers/me') {
        calls += 1;
        if (calls === 1) {
          return new Promise<Response>((resolve) => {
            resolveFirst = resolve;
          });
        }
        return new Response(
          JSON.stringify({
            publisher_id: '01J0SEED000000000000PVB001',
            namespace: 'acme',
            verified: true,
            keys: [],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/registry/plugins') {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    renderPublisherRoute({
      fetch: flakyFetch as unknown as typeof globalThis.fetch,
      permissions: ['registry:read'],
    });

    expect(screen.queryByTestId('publisher-claim')).not.toBeInTheDocument();
    expect(screen.queryByTestId('publisher-key-add')).not.toBeInTheDocument();
    expect(screen.queryByTestId('publish-upload')).not.toBeInTheDocument();
    expect(screen.queryByTestId('version-revoke')).not.toBeInTheDocument();
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    await waitFor(() => {
      expect(resolveFirst).toBeTypeOf('function');
    });

    act(() => {
      resolveFirst(
        new Response(JSON.stringify({ detail: 'Forbidden by Casbin', status: 403 }), {
          status: 403,
          headers: { 'Content-Type': 'application/problem+json' },
        }),
      );
    });

    const retry = await screen.findByTestId('publisher-retry');
    await user.click(retry);
    expect(await screen.findByTestId('publisher-profile-card')).toHaveTextContent('acme');

    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });
});
