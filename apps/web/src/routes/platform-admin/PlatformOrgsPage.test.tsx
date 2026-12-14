import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  ApiClientProvider,
  AuthProvider,
  createAuthController,
  createHugoApiClient,
  createMemoryTokenStore,
  toPermissionSet,
  type PermissionCheck,
} from '../../app';
import type { ScreenLifecycleState } from '../../components/ui';
import { PlatformOrgsPage } from './PlatformOrgsPage';

const OPERATOR_PERMS: readonly PermissionCheck[] = [
  { obj: 'platform_org', act: 'read' },
  { obj: 'platform_org', act: 'write' },
  { obj: 'platform_org', act: 'admin' },
  { obj: 'platform_plan', act: 'read' },
  { obj: 'self', act: 'read' },
];

const READONLY_PERMS: readonly PermissionCheck[] = [
  { obj: 'platform_org', act: 'read' },
  { obj: 'self', act: 'read' },
];

const TENANT_PERMS: readonly PermissionCheck[] = [
  { obj: 'bot', act: 'read' },
  { obj: 'self', act: 'read' },
];

const ACME_ID = '01J0000000000000000000ACME';
const SOLO_ACCT_ID = '01J0000000000000000000SOLO';

function renderPlatformOrgs(opts: {
  fetchImpl: typeof fetch;
  permissions?: readonly PermissionCheck[];
  forcedState?: ScreenLifecycleState;
}) {
  const tokenStore = createMemoryTokenStore({ accessToken: 'test-op-token' });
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
        id: '01J00000000000000000PLAT01',
        email: 'operator@hugo.test',
        name: 'Hugo Operator',
        accountId: '01J0000000000000000000PLAT',
      },
      permissions: toPermissionSet(opts.permissions ?? OPERATOR_PERMS),
      permissionsLoaded: true,
    },
  });
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider client={client}>
        <AuthProvider controller={auth}>
          <PlatformOrgsPage forcedState={opts.forcedState} />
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

describe('CR-030 / CR-034 PlatformOrgsPage (S52 /admin/platform/orgs)', () => {
  it('AC1: lists Teams/Orgs with inference policy badges, filters by kind, and toggles human name <-> raw ID', async () => {
    const user = userEvent.setup();
    const fetchImpl = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const url = new URL(
        typeof input === 'string' ? input : input instanceof URL ? input.href : input.url,
      );
      if (url.pathname === '/api/v1/platform/orgs') {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: ACME_ID,
                name: 'Acme Robotics',
                slug: 'acme',
                plan_id: 'pro',
                plan_name: 'Pro',
                kind: 'org',
                membership_type: 'member',
                member_count: 5,
                max_seats: 25,
                bot_count: 4,
                rule_count: 3,
                cloud_inference_enabled: true,
                allow_personal_byok: false,
                created_at: '2026-01-01T00:00:00Z',
              },
              {
                id: SOLO_ACCT_ID,
                name: 'Solo Personal',
                slug: 'solo-personal',
                plan_id: 'free',
                plan_name: 'Free',
                kind: 'personal',
                membership_type: 'individual',
                member_count: 1,
                bot_count: 1,
                rule_count: 0,
                cloud_inference_enabled: false,
                allow_personal_byok: true,
                created_at: '2026-01-02T00:00:00Z',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/platform/plans') {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    }) as unknown as typeof fetch;

    renderPlatformOrgs({ fetchImpl });

    await waitFor(() => {
      expect(screen.getByTestId(`platform-org-row-${ACME_ID}`)).toBeInTheDocument();
    });

    // Dedicated Manage Organizations screen does not embed Users directory (moved to S57 Manage Users).
    expect(screen.queryByTestId('platform-users-table')).not.toBeInTheDocument();

    // Human-readable names shown by default, hover title carries raw ID, click reveals raw ID, outside click reverts.
    const orgLabel = screen.getByTestId(`platform-org-name-${ACME_ID}`);
    expect(orgLabel).toHaveTextContent('Acme Robotics');
    expect(orgLabel).toHaveAttribute('title', `ID: ${ACME_ID}`);
    await user.click(orgLabel);
    expect(orgLabel).toHaveTextContent(ACME_ID);
    await user.click(screen.getByTestId('platform-orgs-search'));
    expect(orgLabel).toHaveTextContent('Acme Robotics');

    // Non-wrapping Cloud Inference & Personal Tokens policy pills.
    expect(screen.getByTestId(`platform-org-cloud-inference-${ACME_ID}`)).toHaveTextContent(
      'Cloud Inference On',
    );
    expect(screen.getByTestId(`platform-org-personal-byok-${ACME_ID}`)).toHaveTextContent(
      'Personal Tokens Off',
    );

    // Kind filter narrows cleanly.
    await user.selectOptions(screen.getByTestId('platform-orgs-kind-filter'), 'org');
    expect(screen.getByTestId(`platform-org-row-${ACME_ID}`)).toBeInTheDocument();
    expect(screen.queryByTestId(`platform-org-row-${SOLO_ACCT_ID}`)).not.toBeInTheDocument();
  });

  it('AC2: creates and edits a Team/Org including Cloud Inference & Personal BYOK governance policies', async () => {
    const user = userEvent.setup();
    const orgs = [
      {
        id: ACME_ID,
        name: 'Acme Robotics',
        slug: 'acme',
        plan_id: 'pro',
        kind: 'org',
        membership_type: 'member',
        member_count: 5,
        bot_count: 4,
        rule_count: 3,
        cloud_inference_enabled: true,
        allow_personal_byok: true,
        created_at: '2026-01-01T00:00:00Z',
      },
    ];
    let createdPayload: Record<string, unknown> | null = null;
    let patchedPayload: Record<string, unknown> | null = null;

    const fetchImpl = vi.fn(
      async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
        const req = input instanceof Request ? input : new Request(input, init);
        const url = new URL(req.url);
        if (url.pathname === '/api/v1/platform/orgs' && req.method === 'GET') {
          return new Response(JSON.stringify({ items: orgs }), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        if (url.pathname === '/api/v1/platform/plans' && req.method === 'GET') {
          return new Response(
            JSON.stringify({
              items: [
                { id: 'plan-pro', slug: 'pro', display_name: 'Pro', status: 'active' },
                { id: 'plan-ent', slug: 'enterprise', display_name: 'Enterprise', status: 'active' },
              ],
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        if (url.pathname === '/api/v1/platform/orgs' && req.method === 'POST') {
          const body = (await req.json()) as Record<string, unknown>;
          createdPayload = body;
          const created = {
            id: '01J00000000000000000VECT01',
            name: String(body.name),
            slug: String(body.slug),
            plan_id: String(body.plan_id),
            kind: 'org',
            membership_type: 'member',
            member_count: 0,
            bot_count: 0,
            rule_count: 0,
            cloud_inference_enabled: body.cloud_inference_enabled !== false,
            allow_personal_byok: body.allow_personal_byok !== false,
            created_at: '2026-01-03T00:00:00Z',
          };
          orgs.push(created);
          return new Response(JSON.stringify(created), {
            status: 201,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        if (url.pathname === `/api/v1/platform/orgs/${ACME_ID}` && req.method === 'PATCH') {
          const body = (await req.json()) as Record<string, unknown>;
          patchedPayload = body;
          orgs[0] = {
            ...orgs[0]!,
            name: typeof body.name === 'string' ? body.name : orgs[0]!.name,
            cloud_inference_enabled:
              typeof body.cloud_inference_enabled === 'boolean'
                ? body.cloud_inference_enabled
                : orgs[0]!.cloud_inference_enabled,
            allow_personal_byok:
              typeof body.allow_personal_byok === 'boolean'
                ? body.allow_personal_byok
                : orgs[0]!.allow_personal_byok,
          };
          return new Response(JSON.stringify(orgs[0]), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
      },
    ) as unknown as typeof fetch;

    renderPlatformOrgs({ fetchImpl });

    await waitFor(() => {
      expect(screen.getByTestId(`platform-org-row-${ACME_ID}`)).toBeInTheDocument();
    });

    await user.click(screen.getByTestId('platform-org-create-open'));
    await user.type(screen.getByTestId('platform-org-create-name'), 'Vector Labs');
    await user.type(screen.getByTestId('platform-org-create-slug'), 'vector-labs');
    await user.click(screen.getByTestId('platform-org-create-personal-byok'));
    await user.click(screen.getByTestId('platform-org-create-submit'));

    await waitFor(() => {
      expect(createdPayload?.slug).toBe('vector-labs');
      expect(createdPayload?.allow_personal_byok).toBe(false);
      expect(createdPayload?.cloud_inference_enabled).toBe(true);
      expect(screen.getByTestId('platform-orgs-banner')).toHaveTextContent('Vector Labs');
    });

    await user.click(screen.getByTestId(`platform-org-edit-${ACME_ID}`));
    const nameInput = screen.getByTestId('platform-org-edit-name');
    await user.clear(nameInput);
    await user.type(nameInput, 'Acme Robotics Global');
    await user.click(screen.getByTestId('platform-org-edit-cloud-inference'));
    await user.click(screen.getByTestId('platform-org-edit-personal-byok'));
    await user.click(screen.getByTestId('platform-org-edit-save'));

    await waitFor(() => {
      expect(patchedPayload?.cloud_inference_enabled).toBe(false);
      expect(patchedPayload?.allow_personal_byok).toBe(false);
      expect(screen.getByTestId(`platform-org-name-${ACME_ID}`)).toHaveTextContent(
        'Acme Robotics Global',
      );
      expect(screen.getByTestId(`platform-org-cloud-inference-${ACME_ID}`)).toHaveTextContent(
        'Cloud Inference Off',
      );
      expect(screen.getByTestId(`platform-org-personal-byok-${ACME_ID}`)).toHaveTextContent(
        'Personal Tokens Off',
      );
    });
  });

  it('AC4: enforces Casbin gating (403 shell-forbidden without read; read-only hides mutations)', async () => {
    const noopFetch = vi.fn(async () =>
      new Response(JSON.stringify({ items: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    ) as unknown as typeof fetch;

    renderPlatformOrgs({ fetchImpl: noopFetch, permissions: TENANT_PERMS });
    expect(screen.getByTestId('shell-forbidden')).toBeInTheDocument();
    cleanup();

    renderPlatformOrgs({ fetchImpl: noopFetch, permissions: READONLY_PERMS });
    await waitFor(() => {
      expect(screen.getByTestId('screen-platform-orgs')).toBeInTheDocument();
    });
    expect(screen.queryByTestId('platform-org-create-open')).not.toBeInTheDocument();
  });

  it('AC5: supports all 5 UI lifecycle states (loading, empty, error, ready, offline)', () => {
    const noopFetch = vi.fn(
      async () => new Response('{}', { status: 200 }),
    ) as unknown as typeof fetch;

    for (const state of ['loading', 'empty', 'error', 'offline', 'ready'] as const) {
      cleanup();
      renderPlatformOrgs({ fetchImpl: noopFetch, forcedState: state });
      const root = screen.getByTestId('screen-platform-orgs');
      expect(root).toBeInTheDocument();
      if (state === 'ready') {
        expect(within(root).getByTestId('platform-orgs-table')).toBeInTheDocument();
      }
    }
  });
});
