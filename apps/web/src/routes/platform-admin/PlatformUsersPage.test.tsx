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
import { PlatformUsersPage } from './PlatformUsersPage';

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
const BETA_ID = '01J0000000000000000000BETA';
const SOLO_ACCT_ID = '01J0000000000000000000SOLO';
const OWNER_USER_ID = '01J00000000000000000ACME01';
const BETA_USER_ID = '01J00000000000000000BETA01';
const SOLO_USER_ID = '01J00000000000000000SOLO01';

function renderPlatformUsers(opts: {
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
          <PlatformUsersPage forcedState={opts.forcedState} />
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

describe('CR-034 PlatformUsersPage (S57 /admin/platform/users)', () => {
  it('AC1: filters Individual vs Org Users and narrows by specific Organization dropdown', async () => {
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
                kind: 'org',
                membership_type: 'member',
                member_count: 1,
                bot_count: 1,
                rule_count: 0,
                created_at: '2026-01-01T00:00:00Z',
              },
              {
                id: BETA_ID,
                name: 'Beta Corp',
                slug: 'beta',
                plan_id: 'team',
                kind: 'org',
                membership_type: 'member',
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
                memberships: [{ account_id: ACME_ID, account_name: 'Acme Robotics', account_slug: 'acme', account_kind: 'org', role: 'owner' }],
                created_at: '2026-01-01T00:00:00Z',
              },
              {
                id: BETA_USER_ID,
                email: 'lead@beta.test',
                display_name: 'Beta Lead',
                auth_type: 'sso',
                status: 'active',
                membership_type: 'member',
                primary_account_id: BETA_ID,
                primary_account_name: 'Beta Corp',
                primary_account_slug: 'beta',
                primary_account_kind: 'org',
                primary_role: 'admin',
                memberships: [{ account_id: BETA_ID, account_name: 'Beta Corp', account_slug: 'beta', account_kind: 'org', role: 'admin' }],
                created_at: '2026-01-02T00:00:00Z',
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
                created_at: '2026-01-03T00:00:00Z',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    }) as unknown as typeof fetch;

    renderPlatformUsers({ fetchImpl });

    await waitFor(() => {
      expect(screen.getByTestId(`platform-user-row-${SOLO_USER_ID}`)).toBeInTheDocument();
    });

    // Explicit Individual vs Org Member badges.
    expect(screen.getByTestId(`platform-user-type-${SOLO_USER_ID}`)).toHaveTextContent('Individual');
    expect(screen.getByTestId(`platform-user-type-${OWNER_USER_ID}`)).toHaveTextContent('Org Member');

    // Filter to Individual users only.
    await user.click(screen.getByTestId('platform-users-filter-individual'));
    expect(screen.getByTestId(`platform-user-row-${SOLO_USER_ID}`)).toBeInTheDocument();
    expect(screen.queryByTestId(`platform-user-row-${OWNER_USER_ID}`)).not.toBeInTheDocument();

    // Filter by specific Organization (Beta Corp).
    await user.selectOptions(screen.getByTestId('platform-users-org-filter'), BETA_ID);
    expect(screen.getByTestId(`platform-user-row-${BETA_USER_ID}`)).toBeInTheDocument();
    expect(screen.queryByTestId(`platform-user-row-${OWNER_USER_ID}`)).not.toBeInTheDocument();
    expect(screen.queryByTestId(`platform-user-row-${SOLO_USER_ID}`)).not.toBeInTheDocument();
  });

  it('AC2: creates a user, edits user profile/status, assigns/reverts org membership, and surfaces 409 last-owner protection', async () => {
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

    const fetchImpl = vi.fn(
      async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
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
        if (url.pathname === '/api/v1/platform/users' && req.method === 'POST') {
          const body = (await req.json()) as {
            email: string;
            display_name: string;
            membership_type?: string;
          };
          const created = {
            id: '01J00000000000000000NEWU01',
            email: body.email,
            display_name: body.display_name,
            auth_type: 'sso',
            status: 'active',
            membership_type: body.membership_type ?? 'individual',
            primary_account_id: SOLO_ACCT_ID,
            primary_account_name: 'Personal',
            primary_account_slug: 'personal',
            primary_account_kind: 'personal',
            primary_role: 'owner',
            memberships: [],
            created_at: '2026-01-04T00:00:00Z',
          };
          users.push(created);
          return new Response(JSON.stringify(created), {
            status: 201,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        if (url.pathname === `/api/v1/platform/users/${SOLO_USER_ID}` && req.method === 'PATCH') {
          const body = (await req.json()) as { display_name?: string; status?: string };
          users[1] = {
            ...users[1]!,
            display_name: body.display_name ?? users[1]!.display_name,
            status: body.status ?? users[1]!.status,
          };
          return new Response(JSON.stringify(users[1]), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        if (
          url.pathname === `/api/v1/platform/users/${SOLO_USER_ID}/membership` &&
          req.method === 'PUT'
        ) {
          const body = (await req.json()) as {
            membership_type: string;
            account_id?: string;
            role?: string;
          };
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
        if (
          url.pathname === `/api/v1/platform/users/${OWNER_USER_ID}/membership` &&
          req.method === 'PUT'
        ) {
          return new Response(
            JSON.stringify({
              title: 'Conflict',
              detail: 'cannot remove the last owner of an organization',
            }),
            { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
          );
        }
        return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
      },
    ) as unknown as typeof fetch;

    renderPlatformUsers({ fetchImpl });

    await waitFor(() => {
      expect(screen.getByTestId(`platform-user-row-${SOLO_USER_ID}`)).toBeInTheDocument();
    });

    // Create a new Individual user.
    await user.click(screen.getByTestId('platform-user-create-open'));
    await user.type(screen.getByTestId('platform-user-create-email'), 'jane@example.com');
    await user.type(screen.getByTestId('platform-user-create-name'), 'Jane Doe');
    await user.click(screen.getByTestId('platform-user-create-submit'));
    await waitFor(() => {
      expect(screen.getByTestId('platform-users-banner')).toHaveTextContent('Jane Doe');
    });

    // Edit user display name & suspend status.
    await user.click(screen.getByTestId(`platform-user-edit-${SOLO_USER_ID}`));
    const editName = screen.getByTestId('platform-user-edit-name');
    await user.clear(editName);
    await user.type(editName, 'Solo Suspended');
    await user.selectOptions(screen.getByTestId('platform-user-edit-status'), 'suspended');
    await user.click(screen.getByTestId('platform-user-edit-save'));
    await waitFor(() => {
      expect(screen.getByTestId(`platform-user-status-${SOLO_USER_ID}`)).toHaveTextContent(
        'suspended',
      );
    });

    // Assign solo user into Acme as Admin (Team Manager).
    await user.selectOptions(
      screen.getByTestId(`platform-user-role-select-${SOLO_USER_ID}`),
      'admin',
    );
    await user.click(screen.getByTestId(`platform-user-assign-save-${SOLO_USER_ID}`));
    await waitFor(() => {
      expect(screen.getByTestId(`platform-user-type-${SOLO_USER_ID}`)).toHaveTextContent(
        'Org Member',
      );
    });

    // Revert solo user back to Individual.
    await user.click(screen.getByTestId(`platform-user-set-individual-${SOLO_USER_ID}`));
    await waitFor(() => {
      expect(screen.getByTestId(`platform-user-type-${SOLO_USER_ID}`)).toHaveTextContent(
        'Individual',
      );
    });

    // Attempting to revert sole owner triggers 409 Conflict banner.
    await user.click(screen.getByTestId(`platform-user-set-individual-${OWNER_USER_ID}`));
    await waitFor(() => {
      const banner = screen.getByTestId('platform-users-banner');
      expect(banner).toHaveTextContent('Conflict (409)');
      expect(banner).toHaveTextContent('last owner');
    });
  });

  it('AC3: enforces Casbin gating and supports all 5 screen states', async () => {
    const noopFetch = vi.fn(async () =>
      new Response(JSON.stringify({ items: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    ) as unknown as typeof fetch;

    renderPlatformUsers({ fetchImpl: noopFetch, permissions: TENANT_PERMS });
    expect(screen.getByTestId('shell-forbidden')).toBeInTheDocument();
    cleanup();

    renderPlatformUsers({ fetchImpl: noopFetch, permissions: READONLY_PERMS });
    await waitFor(() => {
      expect(screen.getByTestId('screen-platform-users')).toBeInTheDocument();
    });
    expect(screen.queryByTestId('platform-user-create-open')).not.toBeInTheDocument();

    for (const state of ['loading', 'empty', 'error', 'offline', 'ready'] as const) {
      cleanup();
      renderPlatformUsers({ fetchImpl: noopFetch, forcedState: state });
      const root = screen.getByTestId('screen-platform-users');
      expect(root).toBeInTheDocument();
      if (state === 'ready') {
        expect(within(root).getByTestId('platform-users-table')).toBeInTheDocument();
      }
    }
  });
});
