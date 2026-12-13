import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it } from 'vitest';
import type { components } from '@hugo/api-client-ts';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import { AuthProvider, createAuthController, toPermissionSet, type PermissionCheck } from '../../app/auth';
import { CredentialsPage, buildCredentialPayload } from './CredentialsPage';

type Credential = components['schemas']['Credential'];

const SEEDED_CREDENTIAL: Credential = {
  id: '01JCRED0000000000000000001',
  scope: 'account',
  name: 'Acme ERP Prod',
  kind: 'login',
  site_patterns: ['https://erp.acme.test/*'],
  username_hint: 'erp-bot@acme.test',
  key_version: 'kms-v1',
  allowed_tools: ['browser.fill'],
  allowed_bot_ids: ['01JBOTATLAS000000000000001'],
  created_by: '01JUSEROWNER00000000000001',
  rotated_at: '2026-12-10T10:00:00Z',
  version: 1,
  created_at: '2026-12-01T10:00:00Z',
};

function renderCredentials({
  permissions,
  customFetch,
}: {
  permissions: PermissionCheck[];
  customFetch: typeof fetch;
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
          <CredentialsPage />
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

describe('CAP-VAULT-WEB S32 CredentialsPage', () => {
  it('AC1: owner creates, updates bot grants, rotates, and revokes credential with zero plaintext password in DOM', async () => {
    const user = userEvent.setup();
    const SUPER_SECRET = 'SuperSecretVaultPass!9876';
    const ROTATED_SECRET = 'RotatedVaultPass!4321';
    const items: Credential[] = [{ ...SEEDED_CREDENTIAL }];

    const stubFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const parsed = new URL(url, 'http://localhost');

      if (parsed.pathname === '/api/v1/credentials' && method === 'GET') {
        return new Response(JSON.stringify({ items }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      if (parsed.pathname === '/api/v1/credentials' && method === 'POST') {
        const rawBody = input instanceof Request ? await input.text() : String(init?.body ?? '{}');
        const body = JSON.parse(rawBody) as {
          name: string;
          kind: Credential['kind'];
          scope?: Credential['scope'];
          site_patterns?: string[];
          username_hint?: string;
          allowed_bot_ids?: string[];
        };
        const created: Credential = {
          id: '01JCRED0000000000000000002',
          scope: body.scope ?? 'user',
          name: body.name,
          kind: body.kind,
          site_patterns: body.site_patterns ?? [],
          username_hint: body.username_hint,
          key_version: 'kms-v2',
          allowed_tools: [],
          allowed_bot_ids: body.allowed_bot_ids ?? [],
          created_by: '01JUSEROWNER00000000000001',
          version: 1,
          created_at: '2026-12-12T12:00:00Z',
        };
        items.push(created);
        return new Response(JSON.stringify(created), {
          status: 201,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      const grantsMatch = /^\/api\/v1\/credentials\/([^/]+)\/grants$/.exec(parsed.pathname);
      if (grantsMatch && method === 'PUT') {
        const rawBody = input instanceof Request ? await input.text() : String(init?.body ?? '{}');
        const body = JSON.parse(rawBody) as { allowed_bot_ids: string[] };
        const idx = items.findIndex((c) => c.id === grantsMatch[1]);
        items[idx] = { ...items[idx]!, allowed_bot_ids: body.allowed_bot_ids, version: items[idx]!.version + 1 };
        return new Response(JSON.stringify(items[idx]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      const rotateMatch = /^\/api\/v1\/credentials\/([^/]+)\/rotate$/.exec(parsed.pathname);
      if (rotateMatch && method === 'POST') {
        const idx = items.findIndex((c) => c.id === rotateMatch[1]);
        items[idx] = {
          ...items[idx]!,
          version: items[idx]!.version + 1,
          rotated_at: '2026-12-12T15:30:00Z',
        };
        return new Response(JSON.stringify(items[idx]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      const delMatch = /^\/api\/v1\/credentials\/([^/]+)$/.exec(parsed.pathname);
      if (delMatch && method === 'DELETE') {
        const idx = items.findIndex((c) => c.id === delMatch[1]);
        items[idx] = { ...items[idx]!, revoked_at: '2026-12-12T16:00:00Z' };
        return new Response(null, { status: 204 });
      }

      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    };

    renderCredentials({
      permissions: [
        { obj: 'credential', act: 'read' },
        { obj: 'credential', act: 'write' },
        { obj: 'credential', act: 'admin' },
      ],
      customFetch: stubFetch,
    });

    expect(await screen.findByText('Acme ERP Prod')).toBeInTheDocument();

    // Create masked credential (`credential-new` -> `credential-save`)
    await user.click(screen.getByTestId('credential-new'));
    await user.type(screen.getByTestId('credential-name-input'), 'Acme Billing Portal');
    await user.type(screen.getByTestId('credential-site-patterns-input'), 'https://billing.acme.test/*');
    await user.type(screen.getByTestId('credential-username-hint-input'), 'billing@acme.test');
    const secretField = screen.getByTestId('credential-secret-input');
    expect(secretField).toHaveAttribute('type', 'password');
    await user.type(secretField, SUPER_SECRET);
    await user.click(screen.getByTestId('credential-save'));

    expect(await screen.findByText('Acme Billing Portal')).toBeInTheDocument();
    expect(document.body.innerHTML).not.toContain(SUPER_SECRET);

    // Update bot grants (`credential-grants-save`)
    await user.click(screen.getByTestId('credential-grants-open-01JCRED0000000000000000001'));
    const grantsField = screen.getByTestId('credential-grants-input');
    await user.clear(grantsField);
    await user.type(grantsField, '01JBOTATLAS000000000000001, 01JBOTLEDGER00000000000002');
    await user.click(screen.getByTestId('credential-grants-save'));

    expect(await screen.findByTestId('credential-action-banner')).toHaveTextContent('(2 bots)');

    // Rotate secret (`credential-rotate`) and verify rotated_at updates + zero plaintext in DOM
    const rotateButtons = screen.getAllByTestId('credential-rotate');
    await user.click(rotateButtons[0]!);
    const rotateField = screen.getByTestId('credential-rotate-secret-input');
    expect(rotateField).toHaveAttribute('type', 'password');
    await user.type(rotateField, ROTATED_SECRET);
    await user.click(screen.getByTestId('credential-rotate-submit'));

    expect(await screen.findByText(/2026-12-12T15:30:00Z/)).toBeInTheDocument();
    expect(document.body.innerHTML).not.toContain(ROTATED_SECRET);

    // Revoke (`credential-revoke` -> confirm)
    const revokeButtons = screen.getAllByTestId('credential-revoke');
    await user.click(revokeButtons[0]!);
    await user.click(screen.getByTestId('credential-revoke-confirm'));

    expect(await screen.findByText('Revoked')).toBeInTheDocument();
  });

  it('AC2: viewer@acme.test lacking credential:read sees denied state and zero write actions', async () => {
    renderCredentials({
      permissions: [{ obj: 'bot', act: 'read' }],
      customFetch: async () => new Response(JSON.stringify({ items: [] }), { status: 200 }),
    });

    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    expect(screen.getByText(/Unauthorized/i)).toBeInTheDocument();
    expect(screen.queryByTestId('credential-new')).not.toBeInTheDocument();
    expect(screen.queryByTestId('credential-rotate')).not.toBeInTheDocument();
    expect(screen.queryByTestId('credential-revoke')).not.toBeInTheDocument();
  });

  it('AC3: renders all 5 screen states (loading, empty, error, ready, offline)', async () => {
    let resolvePending: (res: Response) => void = () => {};
    const pendingView = renderCredentials({
      permissions: [{ obj: 'credential', act: 'read' }],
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

    const errView = renderCredentials({
      permissions: [{ obj: 'credential', act: 'read' }],
      customFetch: async () => new Response(JSON.stringify({ detail: 'Vault error' }), { status: 500 }),
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    });
    errView.unmount();

    Object.defineProperty(window.navigator, 'onLine', { configurable: true, value: false });
    renderCredentials({
      permissions: [{ obj: 'credential', act: 'read' }],
      customFetch: async () => new Response(JSON.stringify({ items: [] }), { status: 200 }),
    });
    expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
  });

  it('Bugbot R1 #6 & #10: sends canonical per-kind vault payload keys and hides account/non-owned mutations without credential:admin', async () => {
    const user = userEvent.setup();

    // #6: Unit-verify canonical payload mapping matching backend SecretTyper & actions.go
    expect(buildCredentialPayload('login', 'pw123', 'alice@acme.test')).toEqual({
      username: 'alice@acme.test',
      password: 'pw123',
    });
    expect(buildCredentialPayload('password', 'pw123')).toEqual({ password: 'pw123' });
    expect(buildCredentialPayload('api_token', 'tok_abc')).toEqual({ token: 'tok_abc' });
    expect(buildCredentialPayload('totp_seed', ' JBSWY3DPEHPK3PXP ')).toEqual({
      totp_seed: 'JBSWY3DPEHPK3PXP',
    });
    expect(buildCredentialPayload('header_bundle', '{"X-Api-Key":"k1","X-Org":"acme"}')).toEqual({
      'X-Api-Key': 'k1',
      'X-Org': 'acme',
    });
    expect(buildCredentialPayload('header_bundle', 'X-Api-Key: k1\nX-Org: acme')).toEqual({
      'X-Api-Key': 'k1',
      'X-Org': 'acme',
    });
    expect(() => buildCredentialPayload('header_bundle', '{"nested":{"bad":true}}')).toThrow();
    expect(() => buildCredentialPayload('header_bundle', '{malformed')).toThrow();

    // #6 integration: create api_token -> { token }, rotate login -> preserves { username, password }
    const createdPayloads: Array<Record<string, unknown>> = [];
    const rotatedPayloads: Array<Record<string, unknown>> = [];
    const items: Credential[] = [
      { ...SEEDED_CREDENTIAL },
      {
        ...SEEDED_CREDENTIAL,
        id: '01JCREDOTHERUSER0000000002',
        scope: 'user',
        name: 'Other User Personal Login',
        owner_user_id: '01JOTHERUSER00000000000099',
        created_by: '01JOTHERUSER00000000000099',
      },
      {
        ...SEEDED_CREDENTIAL,
        id: '01JCREDMYUSER0000000000003',
        scope: 'user',
        name: 'My Personal Login',
        owner_user_id: '01JUSEROWNER00000000000001',
        created_by: '01JUSEROWNER00000000000001',
      },
    ];

    const stubFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const parsed = new URL(url, 'http://localhost');

      if (parsed.pathname === '/api/v1/credentials' && method === 'GET') {
        return new Response(JSON.stringify({ items }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname === '/api/v1/credentials' && method === 'POST') {
        const raw = input instanceof Request ? await input.text() : String(init?.body ?? '{}');
        const body = JSON.parse(raw) as Record<string, unknown>;
        createdPayloads.push(body);
        const created: Credential = {
          ...SEEDED_CREDENTIAL,
          id: '01JCREDNEWTOKEN00000000004',
          scope: 'bot',
          kind: 'api_token',
          name: String(body.name ?? 'Token'),
        };
        items.push(created);
        return new Response(JSON.stringify(created), {
          status: 201,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      const rotateMatch = /^\/api\/v1\/credentials\/([^/]+)\/rotate$/.exec(parsed.pathname);
      if (rotateMatch && method === 'POST') {
        const raw = input instanceof Request ? await input.text() : String(init?.body ?? '{}');
        rotatedPayloads.push(JSON.parse(raw) as Record<string, unknown>);
        const idx = items.findIndex((c) => c.id === rotateMatch[1]);
        items[idx] = { ...items[idx]!, version: items[idx]!.version + 1 };
        return new Response(JSON.stringify(items[idx]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    };

    // Member has credential:read + credential:write ONLY (NO credential:admin)
    renderCredentials({
      permissions: [
        { obj: 'credential', act: 'read' },
        { obj: 'credential', act: 'write' },
      ],
      customFetch: stubFetch,
    });

    await screen.findByText('Acme ERP Prod');

    // #10: account-scoped card & other-user personal card must hide rotate/grants/revoke!
    const acctCard = screen.getByTestId('credential-card-01JCRED0000000000000000001');
    expect(acctCard.querySelector('[data-testid="credential-rotate"]')).toBeNull();
    expect(acctCard.querySelector('[data-testid="credential-revoke"]')).toBeNull();

    const otherUserCard = screen.getByTestId('credential-card-01JCREDOTHERUSER0000000002');
    expect(otherUserCard.querySelector('[data-testid="credential-rotate"]')).toBeNull();
    expect(otherUserCard.querySelector('[data-testid="credential-revoke"]')).toBeNull();

    // Own personal credential IS mutable by write-only member, and rotating login preserves username_hint!
    const myCard = screen.getByTestId('credential-card-01JCREDMYUSER0000000000003');
    const myRotateBtn = myCard.querySelector('[data-testid="credential-rotate"]') as HTMLElement;
    expect(myRotateBtn).not.toBeNull();
    await user.click(myRotateBtn);
    await user.type(screen.getByTestId('credential-rotate-secret-input'), 'NewLoginPw!77');
    await user.click(screen.getByTestId('credential-rotate-submit'));
    await waitFor(() => {
      expect(rotatedPayloads.length).toBe(1);
    });
    expect(rotatedPayloads[0]?.payload).toEqual({
      username: 'erp-bot@acme.test',
      password: 'NewLoginPw!77',
    });

    // Creating an api_token sends `{ token: ... }` (NOT `{ secret }` or `{ api_token }`)
    await user.click(screen.getByTestId('credential-new'));
    await user.type(screen.getByTestId('credential-name-input'), 'Stripe Live Key');
    await user.selectOptions(screen.getByTestId('credential-kind-select'), 'api_token');
    await user.type(screen.getByTestId('credential-secret-input'), 'sk_test_xyz987');
    await user.click(screen.getByTestId('credential-save'));
    await waitFor(() => {
      expect(createdPayloads.length).toBe(1);
    });
    expect(createdPayloads[0]?.payload).toEqual({ token: 'sk_test_xyz987' });
  });
});
