import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it } from 'vitest';
import type { components } from '@hugo/api-client-ts';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import { AuthProvider, createAuthController, toPermissionSet, type PermissionCheck } from '../../app/auth';
import { CredentialsPage } from './CredentialsPage';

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
});
