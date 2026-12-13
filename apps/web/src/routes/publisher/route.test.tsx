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

function renderPublisherRoute(options: {
  fetch: typeof globalThis.fetch;
  permissions: readonly string[];
}) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const bundle = createHugoApiClient({ fetch: options.fetch });
  const auth = createAuthController({
    apiClient: bundle.client,
    tokenStore: createMemoryTokenStore(),
    initialState: {
      status: 'authenticated',
      user: OWNER_USER,
      permissions: new Set(options.permissions),
      permissionsLoaded: true,
    },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider bundle={bundle}>
        <AuthProvider controller={auth}>
          <PublisherRoute />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
});

describe('WEB-PUBLISHER (S28 /portal/publisher)', () => {
  it('AC1: claims a publisher namespace via publisher-claim from unclaimed 404 empty state', async () => {
    const user = userEvent.setup();
    let publisher: Record<string, unknown> | null = null;
    let claimKey = '';

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/registry/publishers/me' && input.method === 'GET') {
        if (!publisher) {
          return new Response(
            JSON.stringify({ status: 404, code: 'not_found', detail: 'No publisher claimed' }),
            { status: 404, headers: { 'Content-Type': 'application/problem+json' } },
          );
        }
        return new Response(JSON.stringify(publisher), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/registry/publishers' && input.method === 'POST') {
        claimKey = input.headers.get('Idempotency-Key') ?? '';
        const body = (await input.json()) as { namespace: string; domain?: string };
        publisher = {
          publisher_id: '01J0SEED000000000000PVB001',
          namespace: body.namespace,
          verified: false,
          verification_txt_host: `_hugo-publisher.${body.domain ?? 'acme.test'}`,
          verification_txt_value: 'hugo-publisher-verify=tok123',
          keys: [],
        };
        return new Response(JSON.stringify(publisher), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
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

    expect(await screen.findByTestId('publisher-profile-card')).toHaveTextContent('acme');
    expect(screen.getByTestId('publisher-status-banner')).toHaveTextContent('claimed');
    expect(claimKey).toMatch(/^publisher-claim-/);
  });

  it('AC2: adds an Ed25519 signing key via publisher-key-add and lists its fingerprint', async () => {
    const user = userEvent.setup();
    const keys = [
      {
        id: '01J0SEED000000000000PKY001',
        publisher_id: '01J0SEED000000000000PVB001',
        public_key: 'base64:seedKey',
        fingerprint: 'sha256:seedfingerprint001',
        revoked: false,
      },
    ];
    let addKeyIdem = '';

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
        const nextKey = {
          id: '01J0SEED000000000000PKY002',
          publisher_id: '01J0SEED000000000000PVB001',
          public_key: 'base64:newKey',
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

    await user.type(screen.getByTestId('publisher-key-input'), 'base64:newKey');
    await user.click(screen.getByTestId('publisher-key-add'));

    expect(await screen.findByText('sha256:newfingerprint002')).toBeInTheDocument();
    expect(addKeyIdem).toMatch(/^publisher-key-/);
  });

  it('AC3: publishes a signed release via publish-upload and revokes a version via version-revoke', async () => {
    const user = userEvent.setup();
    const plugins = [
      {
        name: 'acme/acme-crm',
        namespace: 'acme',
        description: 'Acme CRM tools',
        listing: 'community',
        latest_version: '1.4.0',
      },
    ];
    const versions = [
      {
        name: 'acme/acme-crm',
        version: '1.4.0',
        digest: 'sha256:322d8aae',
        revoked: false,
      },
    ];
    let publishKey = '';
    let revokeKey = '';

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
        return new Response(JSON.stringify({ items: plugins }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (
        decodeURIComponent(url.pathname) === '/api/v1/registry/plugins/acme/acme-crm/versions' &&
        input.method === 'GET'
      ) {
        return new Response(JSON.stringify({ items: versions }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/registry/publish' && input.method === 'POST') {
        publishKey = input.headers.get('Idempotency-Key') ?? '';
        const newVer = {
          name: 'acme/acme-crm',
          version: '1.5.0',
          digest: 'sha256:9999aaaa',
          revoked: false,
        };
        versions.push(newVer);
        return new Response(JSON.stringify(newVer), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (
        decodeURIComponent(url.pathname) ===
          '/api/v1/registry/plugins/acme/acme-crm/versions/1.4.0/revoke' &&
        input.method === 'POST'
      ) {
        revokeKey = input.headers.get('Idempotency-Key') ?? '';
        versions[0]!.revoked = true;
        return new Response(JSON.stringify({ ...versions[0], reason: 'Security fix' }), {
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

    expect(await screen.findByText('v1.4.0')).toBeInTheDocument();

    // Publish 1.5.0.
    await user.type(screen.getByTestId('publish-bundle-input'), 'ZHVtbXktYnVuZGxl');
    await user.type(screen.getByTestId('publish-signature-input'), 'base64:sig150');
    await user.click(screen.getByTestId('publish-upload'));

    expect(await screen.findByText('v1.5.0')).toBeInTheDocument();
    expect(publishKey).toMatch(/^publish-plugin-/);

    // Revoke 1.4.0.
    const revokeBtns = screen.getAllByTestId('version-revoke');
    await user.click(revokeBtns[0]!);

    await waitFor(() => {
      const firstRow = screen.getAllByTestId('publisher-version-row')[0]!;
      expect(within(firstRow).getByRole('status')).toHaveTextContent('Revoked');
    });
    expect(revokeKey).toMatch(/^version-revoke-/);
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
