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
const OWNER_USER_ID = '01J00000000000000000ACME01';
const SOLO_USER_ID = '01J00000000000000000SOLO01';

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

describe('CR-030 PlatformOrgsPage (S52 /admin/platform/orgs)', () => {
  it('AC1: lists Teams/Orgs and Individual vs Org Member users, filters users, and toggles human name <-> raw ID', async () => {
    const user = userEvent.setup();
    const fetchImpl = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const url = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url);
      if (url.pathname === '/api/v1/platform/orgs') {
        return new Response(
          JSON.stringify({
            items: [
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
                created_at: '2026-01-01T00:00:00Z',
              },
              {
                id: SOLO_ACCT_ID,
                name: 'Solo Personal',
                slug: 'solo-personal',
                plan_id: 'free',
                kind: 'personal',
                membership_type: 'individual',
                member_count: 1,
                bot_count: 1,
                rule_count: 0,
                created_at: '2026-01-02T00:00:00Z',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/platform/users') {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: OWNER_USER_ID,
                email: 'owner@acme.test',
                display_name: 'Acme Owner',
                auth_type: 'sso',
                status: 'active',
                membership_type: 'member',
                primary_account_id: ACME_ID,
                primary_account_name: 'Acme Robotics',
                primary_account_slug: 'acme',
                primary_account_kind: 'org',
                primary_role: 'owner',
                memberships: [],
                created_at: '2026-01-01T00:00:00Z',
              },
              {
                id: SOLO_USER_ID,
                email: 'solo@example.com',
                display_name: 'Solo Builder',
                auth_type: 'sso',
                status: 'active',
                membership_type: 'individual',
                primary_account_id: SOLO_ACCT_ID,
                primary_account_name: 'Solo Personal',
                primary_account_slug: 'solo-personal',
                primary_account_kind: 'personal',
                primary_role: 'owner',
                memberships: [],
                created_at: '2026-01-02T00:00:00Z',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    }) as unknown as typeof fetch;

    renderPlatformOrgs({ fetchImpl });

    await waitFor(() => {
      expect(screen.getByTestId(`platform-org-row-${ACME_ID}`)).toBeInTheDocument();
    });

    // Human-readable names shown by default, hover title carries raw ID, click reveals raw ID, outside click reverts.
    const orgLabel = screen.getByTestId(`platform-org-name-${ACME_ID}`);
    expect(orgLabel).toHaveTextContent('Acme Robotics');
    expect(orgLabel).toHaveAttribute('title', `ID: ${ACME_ID}`);
    await user.click(orgLabel);
    expect(orgLabel).toHaveTextContent(ACME_ID);
    await user.click(screen.getByTestId('platform-orgs-search'));
    expect(orgLabel).toHaveTextContent('Acme Robotics');

    // Explicit Individual vs Org Member badges rendered.
    expect(screen.getByTestId(`platform-user-type-${SOLO_USER_ID}`)).toHaveTextContent('Individual');
    expect(screen.getByTestId(`platform-user-type-${OWNER_USER_ID}`)).toHaveTextContent('Org Member');

    // Filter to Individual users only.
    await user.click(screen.getByTestId('platform-users-filter-individual'));
    expect(screen.getByTestId(`platform-user-row-${SOLO_USER_ID}`)).toBeInTheDocument();
    expect(screen.queryByTestId(`platform-user-row-${OWNER_USER_ID}`)).not.toBeInTheDocument();

    // Verify generous oval horizontal padding on search input (CR-032).
    const userSearchInput = screen.getByTestId('platform-users-search');
    expect(userSearchInput.style.paddingLeft).toBe('14px');
    expect(userSearchInput.style.paddingRight).toBe('14px');
  });

  it('AC2: creates a new Team/Org and edits an existing Org via Platform Org API', async () => {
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
        created_at: '2026-01-01T00:00:00Z',
      },
    ];
    let createdSlug = '';

    const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const req = input instanceof Request ? input : new Request(input, init);
      const url = new URL(req.url);
      if (url.pathname === '/api/v1/platform/orgs' && req.method === 'GET') {
        return new Response(JSON.stringify({ items: orgs }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/platform/orgs' && req.method === 'POST') {
        const body = (await req.json()) as { name: string; slug: string; plan_id: string };
        createdSlug = body.slug;
        const created = {
          id: '01J00000000000000000VECT01',
          name: body.name,
          slug: body.slug,
          plan_id: body.plan_id,
          kind: 'org',
          membership_type: 'member',
          member_count: 0,
          bot_count: 0,
          rule_count: 0,
          created_at: '2026-01-03T00:00:00Z',
        };
        orgs.push(created);
        return new Response(JSON.stringify(created), {
          status: 201,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === `/api/v1/platform/orgs/${ACME_ID}` && req.method === 'PATCH') {
        const body = (await req.json()) as { name?: string };
        orgs[0]!.name = body.name ?? orgs[0]!.name;
        return new Response(JSON.stringify(orgs[0]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/platform/users' && req.method === 'GET') {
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

    await user.click(screen.getByTestId('platform-org-create-open'));
    await user.type(screen.getByTestId('platform-org-create-name'), 'Vector Labs');
    await user.type(screen.getByTestId('platform-org-create-slug'), 'vector-labs');
    await user.click(screen.getByTestId('platform-org-create-submit'));

    await waitFor(() => {
      expect(createdSlug).toBe('vector-labs');
      expect(screen.getByTestId('platform-orgs-banner')).toHaveTextContent('Vector Labs');
    });

    await user.click(screen.getByTestId(`platform-org-edit-${ACME_ID}`));
    const nameInput = screen.getByTestId('platform-org-edit-name');
    await user.clear(nameInput);
    await user.type(nameInput, 'Acme Robotics Global');
    await user.click(screen.getByTestId('platform-org-edit-save'));

    await waitFor(() => {
      expect(screen.getByTestId(`platform-org-name-${ACME_ID}`)).toHaveTextContent(
        'Acme Robotics Global',
      );
    });
  });

  it('AC3: assigns an Individual user to an Org, reverts to Individual, and surfaces 409 last-owner protection', async () => {
    const user = userEvent.setup();
    const users = [
      {
        id: OWNER_USER_ID,
        email: 'owner@acme.test',
        display_name: 'Acme Owner',
        auth_type: 'sso',
        status: 'active',
        membership_type: 'member',
        primary_account_id: ACME_ID,
        primary_account_name: 'Acme Robotics',
        primary_account_slug: 'acme',
        primary_account_kind: 'org',
        primary_role: 'owner',
        memberships: [],
        created_at: '2026-01-01T00:00:00Z',
      },
      {
        id: SOLO_USER_ID,
        email: 'solo@example.com',
        display_name: 'Solo Builder',
        auth_type: 'sso',
        status: 'active',
        membership_type: 'individual',
        primary_account_id: SOLO_ACCT_ID,
        primary_account_name: 'Solo Personal',
        primary_account_slug: 'solo-personal',
        primary_account_kind: 'personal',
        primary_role: 'owner',
        memberships: [],
        created_at: '2026-01-02T00:00:00Z',
      },
    ];

    const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const req = input instanceof Request ? input : new Request(input, init);
      const url = new URL(req.url);
      if (url.pathname === '/api/v1/platform/orgs') {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: ACME_ID,
                name: 'Acme Robotics',
                slug: 'acme',
                plan_id: 'pro',
                kind: 'org',
                membership_type: 'member',
                member_count: 1,
                bot_count: 1,
                rule_count: 1,
                created_at: '2026-01-01T00:00:00Z',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/platform/users' && req.method === 'GET') {
        return new Response(JSON.stringify({ items: users }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === `/api/v1/platform/users/${SOLO_USER_ID}/membership` && req.method === 'PUT') {
        const body = (await req.json()) as { membership_type: string; account_id?: string; role?: string };
        if (body.membership_type === 'member') {
          users[1] = {
            ...users[1]!,
            membership_type: 'member',
            primary_account_id: body.account_id ?? ACME_ID,
            primary_account_name: 'Acme Robotics',
            primary_account_slug: 'acme',
            primary_account_kind: 'org',
            primary_role: body.role ?? 'admin',
          };
        } else {
          users[1] = {
            ...users[1]!,
            membership_type: 'individual',
            primary_account_id: SOLO_ACCT_ID,
            primary_account_name: 'Solo Personal',
            primary_account_slug: 'solo-personal',
            primary_account_kind: 'personal',
            primary_role: 'owner',
          };
        }
        return new Response(JSON.stringify(users[1]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === `/api/v1/platform/users/${OWNER_USER_ID}/membership` && req.method === 'PUT') {
        return new Response(
          JSON.stringify({
            title: 'Conflict',
            detail: 'cannot remove the last owner of an organization',
          }),
          { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
        );
      }
      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    }) as unknown as typeof fetch;

    renderPlatformOrgs({ fetchImpl });

    await waitFor(() => {
      expect(screen.getByTestId(`platform-user-row-${SOLO_USER_ID}`)).toBeInTheDocument();
    });

    // Assign solo user into Acme as Admin (Team Manager).
    await user.selectOptions(screen.getByTestId(`platform-user-role-select-${SOLO_USER_ID}`), 'admin');
    await user.click(screen.getByTestId(`platform-user-assign-save-${SOLO_USER_ID}`));

    await waitFor(() => {
      expect(screen.getByTestId(`platform-user-type-${SOLO_USER_ID}`)).toHaveTextContent('Org Member');
    });

    // Revert solo user back to Individual.
    await user.click(screen.getByTestId(`platform-user-set-individual-${SOLO_USER_ID}`));
    await waitFor(() => {
      expect(screen.getByTestId(`platform-user-type-${SOLO_USER_ID}`)).toHaveTextContent('Individual');
    });

    // Attempting to revert sole owner triggers 409 Conflict banner.
    await user.click(screen.getByTestId(`platform-user-set-individual-${OWNER_USER_ID}`));
    await waitFor(() => {
      const banner = screen.getByTestId('platform-orgs-banner');
      expect(banner).toHaveTextContent('Conflict (409)');
      expect(banner).toHaveTextContent('last owner');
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
    const noopFetch = vi.fn(async () => new Response('{}', { status: 200 })) as unknown as typeof fetch;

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
