import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiClientProvider, createHugoApiClient, createMemoryTokenStore } from '../../app/api';
import { AuthProvider, createAuthController, type AuthUser } from '../../app/auth';
import { SsoProvidersRoute } from './route';

const OWNER_USER: AuthUser = {
  id: '01J00000000000000000ACME01',
  email: 'owner@acme.test',
  name: 'Acme Owner',
  accountId: '01J0000000000000000000ACME',
};

function renderSsoRoute(options: {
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
          <SsoProvidersRoute />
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

describe('WEB-SSO-PROVIDERS (S26 /portal/sso)', () => {
  it('AC1: opens form with oidc-new, creates provider via oidc-save with Idempotency-Key, lists it, and never displays secret reference', async () => {
    const user = userEvent.setup();
    const providers: Array<Record<string, unknown>> = [];
    let createIdemKey = '';
    const secretRefInput = 'gsm:projects/acme/secrets/okta-client-secret';

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/oidc-providers' && input.method === 'GET') {
        return new Response(JSON.stringify({ items: providers }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/oidc-providers' && input.method === 'POST') {
        createIdemKey = input.headers.get('Idempotency-Key') ?? '';
        const body = (await input.json()) as Record<string, unknown>;
        const created = {
          id: '01J00000000000000000OIDC01',
          idp: body.idp,
          issuer: body.issuer,
          client_id: body.client_id,
          redirect_uris: body.redirect_uris,
          enabled: body.enabled,
          provider_preset: body.provider_preset,
        };
        providers.push(created);
        return new Response(JSON.stringify(created), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    const { container } = renderSsoRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['oidc_provider:admin'],
    });

    // Initially empty state.
    expect(await screen.findByText('No OIDC providers configured')).toBeInTheDocument();

    // Open provider form.
    await user.click(screen.getByTestId('oidc-new'));
    expect(screen.getByTestId('oidc-form-card')).toBeInTheDocument();

    await user.type(screen.getByTestId('oidc-idp'), 'okta');
    await user.type(screen.getByTestId('oidc-issuer'), 'https://acme.okta.com/oauth2/default');
    await user.type(screen.getByTestId('oidc-client-id'), 'hugo-okta-client');
    await user.type(screen.getByTestId('oidc-secret-ref'), secretRefInput);
    await user.click(screen.getByTestId('oidc-save'));

    expect(await screen.findByText('https://acme.okta.com/oauth2/default')).toBeInTheDocument();
    expect(screen.getByTestId('oidc-status-banner')).toHaveTextContent('okta');
    expect(createIdemKey).toMatch(/^oidc-create-/);

    // Secret reference is cleared and never appears anywhere in rendered DOM.
    expect(container.textContent).not.toContain(secretRefInput);
    expect(container.textContent).not.toContain('okta-client-secret');
  });

  it('AC2: disables/labels unpersisted OIDC controls, rejects raw secrets client-side, edits existing provider, and omits disabled unpersisted fields from PATCH', async () => {
    const user = userEvent.setup();
    const providers = [
      {
        id: '01J00000000000000000OIDC01',
        idp: 'fake',
        issuer: 'https://hugo.localtest.me/fake/idp',
        client_id: 'hugo-web',
        redirect_uris: ['https://hugo.localtest.me/api/v1/auth/sso/callback'],
        allowed_domains: ['acme.test'],
        enabled: true,
      },
    ];
    let patchCalled = false;
    let lastPatchBody: Record<string, unknown> | null = null;

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/oidc-providers' && input.method === 'GET') {
        return new Response(JSON.stringify({ items: providers }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (
        url.pathname === '/api/v1/oidc-providers/01J00000000000000000OIDC01' &&
        input.method === 'PATCH'
      ) {
        patchCalled = true;
        const body = (await input.json()) as Record<string, unknown>;
        lastPatchBody = body;
        providers[0] = {
          ...providers[0]!,
          client_id: String(body.client_id ?? 'hugo-web'),
        };
        return new Response(JSON.stringify(providers[0]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    renderSsoRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['oidc_provider:admin'],
    });

    expect(await screen.findByText('https://hugo.localtest.me/fake/idp')).toBeInTheDocument();

    await user.click(screen.getByTestId('oidc-edit'));

    // Unpersisted backend fields (G-048) are disabled and explicitly labelled.
    expect(screen.getByTestId('oidc-preset')).toBeDisabled();
    expect(screen.getByTestId('oidc-allowed-domains')).toBeDisabled();
    expect(screen.getByTestId('oidc-jit-toggle')).toHaveAttribute('aria-disabled', 'true');
    expect(screen.getByTestId('oidc-form-card')).toHaveTextContent('Not enforced yet');

    await user.type(screen.getByTestId('oidc-secret-ref'), 'raw-plaintext-secret');
    await user.click(screen.getByTestId('oidc-save'));

    expect(await screen.findByTestId('oidc-form-error')).toHaveTextContent(
      'Secret reference must use an env:, gsm:, or keychain: prefix',
    );
    expect(patchCalled).toBe(false);

    // Clear secret input and update client_id cleanly; PATCH omits disabled/unpersisted fields
    // so partial-update semantics never clear stored allowed_domains.
    await user.clear(screen.getByTestId('oidc-secret-ref'));
    const clientInput = screen.getByTestId('oidc-client-id');
    await user.clear(clientInput);
    await user.type(clientInput, 'hugo-web-v2');
    await user.click(screen.getByTestId('oidc-save'));

    expect(await screen.findByText('hugo-web-v2')).toBeInTheDocument();
    expect(patchCalled).toBe(true);
    expect(lastPatchBody).not.toBeNull();
    expect(lastPatchBody).not.toHaveProperty('allowed_domains');
    expect(lastPatchBody).not.toHaveProperty('provider_preset');
    expect(lastPatchBody).not.toHaveProperty('jit_provision');
    expect(lastPatchBody).not.toHaveProperty('jit_default_plan_id');
  });

  it('AC3: probes an OIDC provider via oidc-test, disables all oidc-test buttons while in flight, and surfaces HTTP 503 unreachable issuer cleanly', async () => {
    const user = userEvent.setup();
    let testKey = '';
    let probeCalls = 0;
    let resolveProbe!: (res: Response) => void;

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/oidc-providers' && input.method === 'GET') {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: '01J00000000000000000OIDC01',
                idp: 'fake',
                issuer: 'https://hugo.localtest.me/fake/idp',
                client_id: 'hugo-web',
                redirect_uris: ['https://hugo.localtest.me/api/v1/auth/sso/callback'],
                enabled: true,
              },
              {
                id: '01J00000000000000000OIDC02',
                idp: 'okta',
                issuer: 'https://unreachable.okta.example/oauth2/default',
                client_id: 'hugo-okta',
                redirect_uris: ['https://hugo.localtest.me/api/v1/auth/sso/callback'],
                enabled: false,
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (
        url.pathname === '/api/v1/oidc-providers/01J00000000000000000OIDC01:test' &&
        input.method === 'POST'
      ) {
        probeCalls += 1;
        testKey = input.headers.get('Idempotency-Key') ?? '';
        return new Promise<Response>((resolve) => {
          resolveProbe = resolve;
        });
      }
      if (
        url.pathname === '/api/v1/oidc-providers/01J00000000000000000OIDC02:test' &&
        input.method === 'POST'
      ) {
        probeCalls += 1;
        return new Response(
          JSON.stringify({
            status: 503,
            code: 'upstream_unavailable',
            detail: 'oidc provider unavailable',
          }),
          { status: 503, headers: { 'Content-Type': 'application/problem+json' } },
        );
      }
      return new Response('{}', { status: 404 });
    });

    renderSsoRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['oidc_provider:admin'],
    });

    const testButtons = await screen.findAllByTestId('oidc-test');
    expect(testButtons).toHaveLength(2);

    await user.click(testButtons[0]!);
    await waitFor(() => {
      expect(resolveProbe).toBeTypeOf('function');
    });

    // Both providers' test buttons are disabled while probe 1 is in flight.
    expect(testButtons[0]).toBeDisabled();
    expect(testButtons[1]).toBeDisabled();
    expect(probeCalls).toBe(1);

    act(() => {
      resolveProbe(
        new Response(
          JSON.stringify({
            id: '01J00000000000000000OIDC01',
            idp: 'fake',
            issuer: 'https://hugo.localtest.me/fake/idp',
            reachable: true,
            discovery_reachable: true,
            jwks_reachable: true,
            latency_ms: 18,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        ),
      );
    });

    const resultCard = await screen.findByTestId('oidc-test-result');
    expect(resultCard).toHaveTextContent('Reachable');
    expect(resultCard).toHaveTextContent('Discovery OK');
    expect(resultCard).toHaveTextContent('JWKS OK');
    expect(resultCard).toHaveTextContent('18 ms');
    expect(testKey).toMatch(/^oidc-test-/);
    await waitFor(() => {
      expect(testButtons[0]).not.toBeDisabled();
      expect(testButtons[1]).not.toBeDisabled();
    });

    // Unreachable issuer returns HTTP 503 upstream_unavailable and renders cleanly in oidc-test-result.
    await user.click(testButtons[1]!);
    const unreachableCard = await screen.findByTestId('oidc-test-result');
    expect(unreachableCard).toHaveTextContent('Unreachable');
    expect(unreachableCard).toHaveTextContent('Discovery failed');
    expect(unreachableCard).toHaveTextContent('JWKS failed');
    expect(unreachableCard).toHaveTextContent('HTTP 503');
    expect(unreachableCard).toHaveTextContent('oidc provider unavailable');
  });

  it('AC4: gates screen via oidc_provider:admin permission and AC6: supports loading, 403 error+retry, ready, and offline states', async () => {
    const user = userEvent.setup();

    // Viewer lacks oidc_provider:admin -> forbidden screen, zero provider controls.
    const { unmount } = renderSsoRoute({
      fetch: vi.fn() as unknown as typeof globalThis.fetch,
      permissions: ['member:read'],
    });
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
    expect(screen.queryByTestId('oidc-new')).not.toBeInTheDocument();
    unmount();

    // Loading -> 403 error -> retry -> ready -> offline.
    let resolveFirst!: (res: Response) => void;
    let calls = 0;
    const flakyFetch = vi.fn(async (): Promise<Response> => {
      calls += 1;
      if (calls === 1) {
        return new Promise<Response>((resolve) => {
          resolveFirst = resolve;
        });
      }
      return new Response(
        JSON.stringify({
          items: [
            {
              id: 'p1',
              idp: 'fake',
              issuer: 'https://hugo.localtest.me/fake/idp',
              client_id: 'hugo-web',
              enabled: true,
            },
          ],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    });

    renderSsoRoute({
      fetch: flakyFetch as unknown as typeof globalThis.fetch,
      permissions: ['oidc_provider:admin'],
    });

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

    const retry = await screen.findByTestId('sso-retry');
    await user.click(retry);
    expect(await screen.findByText('https://hugo.localtest.me/fake/idp')).toBeInTheDocument();

    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });
});
