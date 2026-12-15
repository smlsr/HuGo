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

  it('CR-049 AC1/AC3/AC4: invites a user with explicit plan, filters INVITED, updates/resends/revokes invite, and blocks/restores an active user', async () => {
    const user = userEvent.setup();
    const INVITED_USER_ID = '01J0000000000000000INV0001';
    const INVITE_ID = '01J0000000000000000INVREC1';
    const users = [
      {
        id: SOLO_USER_ID,
        email: 'solo@example.com',
        display_name: 'Solo User',
        status: 'active',
        membership_type: 'individual',
        primary_account_id: SOLO_ACCT_ID,
        primary_account_slug: 'solo-user',
        primary_account_name: 'Solo User Personal',
        primary_account_kind: 'personal',
        primary_role: 'owner',
        primary_plan_id: 'free',
        primary_plan_name: 'Free',
        account_blocked: false,
        personal_plan_blocked: false,
        memberships: [],
      },
    ];
    const invitePosts: Array<Record<string, unknown>> = [];
    const invitePatches: Array<Record<string, unknown>> = [];
    const userPatches: Array<Record<string, unknown>> = [];
    let revokedInviteId: string | null = null;

    const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const req = input instanceof Request ? input : new Request(input, init);
      const url = new URL(req.url, 'http://localhost');
      const method = req.method.toUpperCase();

      if (url.pathname === '/api/v1/platform/orgs') {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/platform/plans') {
        return new Response(
          JSON.stringify({
            items: [
              { id: 'free', slug: 'free', display_name: 'Free', status: 'active' },
              { id: 'pro', slug: 'pro', display_name: 'Pro', status: 'active' },
              {
                id: 'blocked',
                slug: 'blocked',
                display_name: 'Blocked / Deactivated',
                status: 'active',
                system_protected: true,
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/platform/users' && method === 'GET') {
        return new Response(JSON.stringify({ items: users }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/platform/invites' && method === 'POST') {
        const body = (await req.json()) as Record<string, unknown>;
        invitePosts.push(body);
        users.push({
          id: INVITED_USER_ID,
          email: String(body.email),
          display_name: String(body.display_name ?? body.email),
          status: 'invited',
          membership_type: 'individual',
          primary_account_id: '',
          primary_account_slug: '',
          primary_account_name: '',
          primary_account_kind: 'personal',
          primary_role: '',
          primary_plan_id: String(body.plan_id ?? 'pro'),
          primary_plan_name: body.plan_id === 'pro' ? 'Pro' : 'Free',
          account_blocked: false,
          personal_plan_blocked: false,
          memberships: [],
          ...( {
            invite_id: INVITE_ID,
            invited_plan_id: String(body.plan_id ?? 'pro'),
            invited_plan_name: body.plan_id === 'pro' ? 'Pro' : 'Free',
          } as Record<string, unknown> ),
        } as (typeof users)[number]);
        return new Response(
          JSON.stringify({
            id: INVITE_ID,
            email: body.email,
            user_id: INVITED_USER_ID,
            plan_id: body.plan_id,
            plan_name: 'Pro',
            status: 'pending',
          }),
          { status: 201, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === `/api/v1/platform/invites/${INVITE_ID}` && method === 'PATCH') {
        const body = (await req.json()) as Record<string, unknown>;
        invitePatches.push(body);
        const target = users.find((u) => u.id === INVITED_USER_ID) as Record<string, unknown> | undefined;
        if (target && body.plan_id) {
          target.invited_plan_id = body.plan_id;
          target.invited_plan_name = body.plan_id === 'free' ? 'Free' : 'Pro';
        }
        return new Response(
          JSON.stringify({
            id: INVITE_ID,
            email: 'vip@acme.test',
            user_id: INVITED_USER_ID,
            plan_id: body.plan_id ?? 'pro',
            plan_name: body.plan_id === 'free' ? 'Free' : 'Pro',
            status: 'pending',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === `/api/v1/platform/invites/${INVITE_ID}` && method === 'DELETE') {
        revokedInviteId = INVITE_ID;
        const target = users.find((u) => u.id === INVITED_USER_ID);
        if (target) target.status = 'disabled';
        return new Response(
          JSON.stringify({
            id: INVITE_ID,
            email: 'vip@acme.test',
            user_id: INVITED_USER_ID,
            plan_id: 'free',
            status: 'revoked',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === `/api/v1/platform/users/${SOLO_USER_ID}` && method === 'PATCH') {
        const body = (await req.json()) as Record<string, unknown>;
        userPatches.push(body);
        const target = users.find((u) => u.id === SOLO_USER_ID);
        if (target) {
          target.status = String(body.status ?? target.status);
          target.primary_plan_id = String(body.plan_id ?? target.primary_plan_id);
          target.primary_plan_name =
            target.primary_plan_id === 'blocked' ? 'Blocked / Deactivated' : 'Free';
          target.personal_plan_blocked = target.primary_plan_id === 'blocked';
          target.account_blocked =
            target.status === 'blocked' || target.personal_plan_blocked;
        }
        return new Response(JSON.stringify(target), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    }) as unknown as typeof fetch;

    renderPlatformUsers({ fetchImpl });

    await waitFor(() => {
      expect(screen.getByTestId(`platform-user-row-${SOLO_USER_ID}`)).toBeInTheDocument();
    });

    // AC1 & AC3: Invite vip@acme.test onto Pro plan.
    await user.click(screen.getByTestId('platform-users-invite-toggle'));
    await user.type(screen.getByTestId('platform-invite-email'), 'vip@acme.test');
    await user.type(screen.getByTestId('platform-invite-display-name'), 'VIP Invitee');
    await user.selectOptions(screen.getByTestId('platform-invite-plan'), 'pro');
    await user.type(screen.getByTestId('platform-invite-note'), 'Design partner');
    await user.click(screen.getByTestId('platform-invite-submit'));

    await waitFor(() => {
      expect(invitePosts.length).toBe(1);
      expect(screen.getByTestId(`platform-user-status-${INVITED_USER_ID}`)).toHaveTextContent(
        'INVITED',
      );
    });
    expect(invitePosts[0]).toMatchObject({
      email: 'vip@acme.test',
      display_name: 'VIP Invitee',
      plan_id: 'pro',
      note: 'Design partner',
    });

    // Filter to Invited only.
    await user.click(screen.getByTestId('platform-users-filter-invited'));
    expect(screen.getByTestId(`platform-user-row-${INVITED_USER_ID}`)).toBeInTheDocument();
    expect(screen.queryByTestId(`platform-user-row-${SOLO_USER_ID}`)).not.toBeInTheDocument();

    // Update invited plan, resend, and revoke invite.
    await user.selectOptions(screen.getByTestId(`platform-invite-plan-select-${INVITE_ID}`), 'free');
    await user.click(screen.getByTestId(`platform-invite-resend-${INVITE_ID}`));
    await waitFor(() => {
      expect(invitePatches.length).toBe(2);
    });
    await user.click(screen.getByTestId(`platform-invite-revoke-${INVITE_ID}`));
    await waitFor(() => {
      expect(revokedInviteId).toBe(INVITE_ID);
    });

    // Switch back to All, block Solo User onto blocked plan (keeping status active), then restore back to Free.
    await user.click(screen.getByTestId('platform-users-filter-all'));
    await waitFor(() => {
      expect(screen.getByTestId(`platform-user-block-${SOLO_USER_ID}`)).toBeInTheDocument();
    });
    await user.click(screen.getByTestId(`platform-user-block-${SOLO_USER_ID}`));
    await waitFor(() => {
      expect(screen.getByTestId(`platform-user-status-${SOLO_USER_ID}`)).toHaveTextContent(
        'active',
      );
      expect(screen.getByTestId(`platform-user-plan-${SOLO_USER_ID}`)).toHaveTextContent(
        'Blocked / Deactivated',
      );
      expect(screen.getByTestId(`platform-user-restore-${SOLO_USER_ID}`)).toBeInTheDocument();
    });
    await user.click(screen.getByTestId(`platform-user-restore-${SOLO_USER_ID}`));
    await waitFor(() => {
      expect(screen.getByTestId(`platform-user-status-${SOLO_USER_ID}`)).toHaveTextContent(
        'active',
      );
      expect(screen.getByTestId(`platform-user-plan-${SOLO_USER_ID}`)).toHaveTextContent('Free');
    });
    expect(userPatches).toEqual([
      { plan_id: 'blocked' },
      { status: 'active', plan_id: 'free' },
    ]);
  });

  it('CR-049 Bugbot Regressions: org member edits omit plan_id (no 409 / personal plan clobber) and Block/Restore keeps active status', async () => {
    const user = userEvent.setup();
    const DUAL_USER_ID = '01J0000000000000000DUAL001';
    const SUSPENDED_USER_ID = '01J0000000000000000SUSP001';
    const STATUS_BLOCKED_ORG_USER_ID = '01J0000000000000000SBO0001';
    const ORG_PLAN_BLOCKED_USER_ID = '01J0000000000000000OPB0001';
    const SECONDARY_ORG_BLOCKED_USER_ID = '01J0000000000000000SOB0001';
    const PERSONAL_BLOCKED_ORG_USER_ID = '01J0000000000000000PBO0001';

    type MockUser = {
      id: string;
      email: string;
      display_name: string;
      status: string;
      membership_type: 'individual' | 'member';
      primary_account_id: string;
      primary_account_slug: string;
      primary_account_name: string;
      primary_account_kind: 'personal' | 'org';
      primary_role: string;
      primary_plan_id: string;
      primary_plan_name: string;
      account_blocked: boolean;
      personal_plan_blocked: boolean;
      memberships: Array<{
        account_id: string;
        account_name: string;
        account_slug: string;
        account_kind: 'personal' | 'org';
        role: string;
      }>;
    };

    const users: MockUser[] = [
      {
        id: OWNER_USER_ID,
        email: 'owner@acme.test',
        display_name: 'Acme Owner',
        status: 'active',
        membership_type: 'member',
        primary_account_id: ACME_ID,
        primary_account_slug: 'acme',
        primary_account_name: 'Acme Robotics',
        primary_account_kind: 'org',
        primary_role: 'owner',
        primary_plan_id: 'team',
        primary_plan_name: 'Team',
        account_blocked: false,
        personal_plan_blocked: false,
        memberships: [
          {
            account_id: ACME_ID,
            account_name: 'Acme Robotics',
            account_slug: 'acme',
            account_kind: 'org',
            role: 'owner',
          },
        ],
      },
      {
        id: DUAL_USER_ID,
        email: 'dual@acme.test',
        display_name: 'Dual Member',
        status: 'active',
        membership_type: 'member',
        primary_account_id: ACME_ID,
        primary_account_slug: 'acme',
        primary_account_name: 'Acme Robotics',
        primary_account_kind: 'org',
        primary_role: 'member',
        primary_plan_id: 'team',
        primary_plan_name: 'Team',
        account_blocked: false,
        personal_plan_blocked: false,
        memberships: [
          {
            account_id: ACME_ID,
            account_name: 'Acme Robotics',
            account_slug: 'acme',
            account_kind: 'org',
            role: 'member',
          },
          {
            account_id: SOLO_ACCT_ID,
            account_name: 'Dual Personal',
            account_slug: 'dual-personal',
            account_kind: 'personal',
            role: 'owner',
          },
        ],
      },
      {
        id: SUSPENDED_USER_ID,
        email: 'suspended@example.com',
        display_name: 'Suspended User',
        status: 'suspended',
        membership_type: 'individual',
        primary_account_id: '01J0000000000000000SUSPACC',
        primary_account_slug: 'suspended-personal',
        primary_account_name: 'Suspended Personal',
        primary_account_kind: 'personal',
        primary_role: 'owner',
        primary_plan_id: 'blocked',
        primary_plan_name: 'Blocked / Deactivated',
        account_blocked: true,
        personal_plan_blocked: true,
        memberships: [],
      },
      {
        id: STATUS_BLOCKED_ORG_USER_ID,
        email: 'statusblocked@acme.test',
        display_name: 'Status Blocked Org Member',
        status: 'blocked',
        membership_type: 'member',
        primary_account_id: ACME_ID,
        primary_account_slug: 'acme',
        primary_account_name: 'Acme Robotics',
        primary_account_kind: 'org',
        primary_role: 'member',
        primary_plan_id: 'enterprise',
        primary_plan_name: 'Enterprise',
        account_blocked: true,
        personal_plan_blocked: false,
        memberships: [
          {
            account_id: ACME_ID,
            account_name: 'Acme Robotics',
            account_slug: 'acme',
            account_kind: 'org',
            role: 'member',
          },
        ],
      },
      {
        id: ORG_PLAN_BLOCKED_USER_ID,
        email: 'orgplanblocked@acme.test',
        display_name: 'Org Plan Blocked Member',
        status: 'active',
        membership_type: 'member',
        primary_account_id: '01J0000000000000000BLKO001',
        primary_account_slug: 'blocked-org',
        primary_account_name: 'Blocked Org',
        primary_account_kind: 'org',
        primary_role: 'member',
        primary_plan_id: 'blocked',
        primary_plan_name: 'Blocked / Deactivated',
        account_blocked: true,
        personal_plan_blocked: false,
        memberships: [
          {
            account_id: '01J0000000000000000BLKO001',
            account_name: 'Blocked Org',
            account_slug: 'blocked-org',
            account_kind: 'org',
            role: 'member',
          },
        ],
      },
      {
        id: SECONDARY_ORG_BLOCKED_USER_ID,
        email: 'secondaryorgblocked@acme.test',
        display_name: 'Secondary Org Blocked Member',
        status: 'active',
        membership_type: 'member',
        primary_account_id: ACME_ID,
        primary_account_slug: 'acme',
        primary_account_name: 'Acme Robotics',
        primary_account_kind: 'org',
        primary_role: 'member',
        primary_plan_id: 'enterprise',
        primary_plan_name: 'Enterprise',
        account_blocked: false,
        personal_plan_blocked: false,
        memberships: [
          {
            account_id: ACME_ID,
            account_name: 'Acme Robotics',
            account_slug: 'acme',
            account_kind: 'org',
            role: 'member',
          },
          {
            account_id: '01J0000000000000000BLKO001',
            account_name: 'Blocked Org',
            account_slug: 'blocked-org',
            account_kind: 'org',
            role: 'member',
          },
        ],
      },
      {
        id: PERSONAL_BLOCKED_ORG_USER_ID,
        email: 'personalblockedorg@acme.test',
        display_name: 'Personal Blocked Org Member',
        status: 'active',
        membership_type: 'member',
        primary_account_id: ACME_ID,
        primary_account_slug: 'acme',
        primary_account_name: 'Acme Robotics',
        primary_account_kind: 'org',
        primary_role: 'member',
        primary_plan_id: 'enterprise',
        primary_plan_name: 'Enterprise',
        account_blocked: true,
        personal_plan_blocked: true,
        memberships: [
          {
            account_id: ACME_ID,
            account_name: 'Acme Robotics',
            account_slug: 'acme',
            account_kind: 'org',
            role: 'member',
          },
          {
            account_id: '01J0000000000000000PBOACC1',
            account_name: 'Personal Blocked Workspace',
            account_slug: 'personal-blocked-org',
            account_kind: 'personal',
            role: 'owner',
          },
        ],
      },
    ];

    const patchesByUser: Record<string, Array<Record<string, unknown>>> = {};

    const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const req = input instanceof Request ? input : new Request(input, init);
      const url = new URL(req.url, 'http://localhost');
      const method = req.method.toUpperCase();

      if (url.pathname === '/api/v1/platform/orgs') {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: ACME_ID,
                name: 'Acme Robotics',
                slug: 'acme',
                plan_id: 'team',
                kind: 'org',
                membership_type: 'member',
                member_count: 2,
                bot_count: 1,
                rule_count: 0,
                created_at: '2026-01-01T00:00:00Z',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/platform/plans') {
        return new Response(
          JSON.stringify({
            items: [
              { id: 'free', slug: 'free', display_name: 'Free', status: 'active' },
              { id: 'pro', slug: 'pro', display_name: 'Pro', status: 'active' },
              { id: 'team', slug: 'team', display_name: 'Team', status: 'active' },
              {
                id: 'blocked',
                slug: 'blocked',
                display_name: 'Blocked / Deactivated',
                status: 'active',
                system_protected: true,
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/platform/users' && method === 'GET') {
        return new Response(JSON.stringify({ items: users }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname.startsWith('/api/v1/platform/users/') && method === 'PATCH') {
        const uid = url.pathname.replace('/api/v1/platform/users/', '');
        const body = (await req.json()) as Record<string, unknown>;
        patchesByUser[uid] = [...(patchesByUser[uid] ?? []), body];
        const target = users.find((u) => u.id === uid);
        if (!target) {
          return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
        }
        if (typeof body.display_name === 'string') target.display_name = body.display_name;
        if (typeof body.status === 'string') target.status = body.status;
        if (typeof body.plan_id === 'string') {
          if (target.primary_account_kind === 'personal') {
            target.primary_plan_id = body.plan_id;
            target.primary_plan_name =
              body.plan_id === 'blocked' ? 'Blocked / Deactivated' : 'Free';
          }
          target.personal_plan_blocked = body.plan_id === 'blocked';
        }
        target.account_blocked =
          target.status === 'blocked' ||
          target.personal_plan_blocked ||
          target.primary_plan_id === 'blocked';
        return new Response(JSON.stringify(target), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    }) as unknown as typeof fetch;

    renderPlatformUsers({ fetchImpl });

    await waitFor(() => {
      expect(screen.getByTestId(`platform-user-row-${OWNER_USER_ID}`)).toBeInTheDocument();
    });

    // 1. Edit display_name on org-only user -> plan selector stays blank, PATCH omits plan_id.
    await user.click(screen.getByTestId(`platform-user-edit-${OWNER_USER_ID}`));
    expect(screen.getByTestId('platform-user-edit-plan')).toHaveValue('');
    const editName = screen.getByTestId('platform-user-edit-name');
    await user.clear(editName);
    await user.type(editName, 'Acme Owner Updated');
    await user.click(screen.getByTestId('platform-user-edit-save'));
    await waitFor(() => {
      expect(patchesByUser[OWNER_USER_ID]?.length).toBe(1);
    });
    expect(patchesByUser[OWNER_USER_ID]?.[0]).toEqual({ display_name: 'Acme Owner Updated' });

    // 2. Edit display_name on dual-membership user -> PATCH omits plan_id (no personal plan clobber).
    await user.click(screen.getByTestId(`platform-user-edit-${DUAL_USER_ID}`));
    expect(screen.getByTestId('platform-user-edit-plan')).toHaveValue('');
    const dualNameInput = screen.getByTestId('platform-user-edit-name');
    await user.clear(dualNameInput);
    await user.type(dualNameInput, 'Dual Member Updated');
    await user.click(screen.getByTestId('platform-user-edit-save'));
    await waitFor(() => {
      expect(patchesByUser[DUAL_USER_ID]?.length).toBe(1);
    });
    expect(patchesByUser[DUAL_USER_ID]?.[0]).toEqual({ display_name: 'Dual Member Updated' });

    // 3. Click Block on org-only user -> sends ONLY `{ plan_id: 'blocked' }`, keeps status active,
    // displays Blocked / Deactivated badge and Restore button; Restore sends `{ status: 'active', plan_id: 'free' }`.
    await user.click(screen.getByTestId(`platform-user-block-${OWNER_USER_ID}`));
    await waitFor(() => {
      expect(screen.getByTestId(`platform-user-status-${OWNER_USER_ID}`)).toHaveTextContent(
        'active',
      );
      expect(screen.getByTestId(`platform-user-plan-${OWNER_USER_ID}`)).toHaveTextContent(
        'Blocked / Deactivated',
      );
      expect(screen.getByTestId(`platform-user-restore-${OWNER_USER_ID}`)).toBeInTheDocument();
    });
    expect(patchesByUser[OWNER_USER_ID]?.[1]).toEqual({ plan_id: 'blocked' });

    await user.click(screen.getByTestId(`platform-user-restore-${OWNER_USER_ID}`));
    await waitFor(() => {
      expect(screen.getByTestId(`platform-user-block-${OWNER_USER_ID}`)).toBeInTheDocument();
      expect(screen.getByTestId(`platform-user-plan-${OWNER_USER_ID}`)).toHaveTextContent('Team');
    });
    expect(patchesByUser[OWNER_USER_ID]?.[2]).toEqual({ status: 'active', plan_id: 'free' });

    // 4. Restoring a previously suspended blocked user restores both status='active' and plan_id='free'.
    await user.click(screen.getByTestId(`platform-user-restore-${SUSPENDED_USER_ID}`));
    await waitFor(() => {
      expect(patchesByUser[SUSPENDED_USER_ID]?.length).toBe(1);
    });
    expect(patchesByUser[SUSPENDED_USER_ID]?.[0]).toEqual({
      status: 'active',
      plan_id: 'free',
    });

    // 5. Restoring a status-blocked org member (realistic backend payload: status='blocked'
    // ALWAYS pairs with account_blocked=true, personal_plan_blocked=false) sends ONLY
    // `{ status: 'active' }` and omits plan_id so no personal workspace is provisioned or clobbered.
    await user.click(screen.getByTestId(`platform-user-restore-${STATUS_BLOCKED_ORG_USER_ID}`));
    await waitFor(() => {
      expect(patchesByUser[STATUS_BLOCKED_ORG_USER_ID]?.length).toBe(1);
    });
    expect(patchesByUser[STATUS_BLOCKED_ORG_USER_ID]?.[0]).toEqual({ status: 'active' });

    // 6. Active org member whose PRIMARY org is on plan='blocked' (account_blocked=true,
    // personal_plan_blocked=false) clearly shows 'Org Blocked / Deactivated', hides per-user
    // Restore, and STILL exposes per-user Block so an admin can block them personally.
    expect(screen.getByTestId(`platform-user-plan-${ORG_PLAN_BLOCKED_USER_ID}`)).toHaveTextContent(
      'Org Blocked / Deactivated',
    );
    expect(
      screen.queryByTestId(`platform-user-restore-${ORG_PLAN_BLOCKED_USER_ID}`),
    ).not.toBeInTheDocument();
    expect(screen.getByTestId(`platform-user-block-${ORG_PLAN_BLOCKED_USER_ID}`)).toBeInTheDocument();
    await user.click(screen.getByTestId(`platform-user-block-${ORG_PLAN_BLOCKED_USER_ID}`));
    await waitFor(() => {
      expect(patchesByUser[ORG_PLAN_BLOCKED_USER_ID]?.length).toBe(1);
      expect(
        screen.getByTestId(`platform-user-restore-${ORG_PLAN_BLOCKED_USER_ID}`),
      ).toBeInTheDocument();
    });
    expect(patchesByUser[ORG_PLAN_BLOCKED_USER_ID]?.[0]).toEqual({ plan_id: 'blocked' });
    expect(screen.getByTestId(`platform-user-plan-${ORG_PLAN_BLOCKED_USER_ID}`)).toHaveTextContent(
      /^Blocked \/ Deactivated$/,
    );

    // 7. Active multi-org member whose non-primary secondary org is on plan='blocked'
    // (account_blocked=false, personal_plan_blocked=false) keeps primary plan display
    // ('Enterprise'), hides Restore, and exposes Block.
    expect(
      screen.getByTestId(`platform-user-plan-${SECONDARY_ORG_BLOCKED_USER_ID}`),
    ).toHaveTextContent('Enterprise');
    expect(
      screen.queryByTestId(`platform-user-restore-${SECONDARY_ORG_BLOCKED_USER_ID}`),
    ).not.toBeInTheDocument();
    expect(
      screen.getByTestId(`platform-user-block-${SECONDARY_ORG_BLOCKED_USER_ID}`),
    ).toBeInTheDocument();

    // 8. An active org member whose personal workspace IS on plan='blocked'
    // (account_blocked=true, personal_plan_blocked=true) shows Restore and sends
    // `{ status: 'active', plan_id: 'free' }`.
    await user.click(screen.getByTestId(`platform-user-restore-${PERSONAL_BLOCKED_ORG_USER_ID}`));
    await waitFor(() => {
      expect(patchesByUser[PERSONAL_BLOCKED_ORG_USER_ID]?.length).toBe(1);
    });
    expect(patchesByUser[PERSONAL_BLOCKED_ORG_USER_ID]?.[0]).toEqual({
      status: 'active',
      plan_id: 'free',
    });
  });
});
