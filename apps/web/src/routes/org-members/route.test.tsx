import { QueryClient, QueryClientProvider, onlineManager } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiClientProvider, createHugoApiClient, createMemoryTokenStore } from '../../app/api';
import { AuthProvider, createAuthController, type AuthUser } from '../../app/auth';
import { OrgMembersRoute } from './route';

const ACME_ACCOUNT_ID = '01J0000000000000000000ACME';

const OWNER_USER: AuthUser = {
  id: '01J00000000000000000ACME01',
  email: 'owner@acme.test',
  name: 'Acme Owner',
  accountId: ACME_ACCOUNT_ID,
};

const VIEWER_USER: AuthUser = {
  id: '01J00000000000000000ACME04',
  email: 'viewer@acme.test',
  name: 'Acme Viewer',
  accountId: ACME_ACCOUNT_ID,
};

function renderMembersRoute(options: {
  fetch: typeof globalThis.fetch;
  permissions: readonly string[];
  user?: AuthUser;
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
      user: options.user ?? OWNER_USER,
      permissions: new Set(options.permissions),
      permissionsLoaded: true,
    },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider bundle={bundle}>
        <AuthProvider controller={auth}>
          <OrgMembersRoute />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
  onlineManager.setOnline(true);
  window.dispatchEvent(new Event('online'));
});

describe('WEB-ORG-MEMBERS (S25 /portal/members)', () => {
  it('AC1: invites a member via member-invite with Idempotency-Key and lists the invite', async () => {
    const user = userEvent.setup();
    const idempotencyKeys: string[] = [];
    const members = [
      {
        id: '01J00000000000000000ACME01',
        user_id: '01J00000000000000000ACME01',
        email: 'owner@acme.test',
        display_name: 'Acme Owner',
        role: 'owner',
        status: 'active',
        auth_type: 'oidc',
      },
    ];

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === `/api/v1/accounts/${ACME_ACCOUNT_ID}/members` && input.method === 'GET') {
        return new Response(JSON.stringify({ items: members }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === `/api/v1/accounts/${ACME_ACCOUNT_ID}/members` && input.method === 'POST') {
        idempotencyKeys.push(input.headers.get('Idempotency-Key') ?? '');
        const body = (await input.json()) as { email: string; role: string; display_name?: string };
        const created = {
          id: '01J00000000000000000NEW001',
          user_id: '01J00000000000000000NEW001',
          email: body.email,
          display_name: body.display_name ?? body.email,
          role: body.role,
          status: 'invited',
          auth_type: 'oidc',
        };
        members.push(created);
        return new Response(JSON.stringify(created), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    renderMembersRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['member:read', 'member:admin'],
    });

    expect(await screen.findByText('owner@acme.test')).toBeInTheDocument();

    await user.type(screen.getByTestId('member-invite-email'), 'newbie@acme.test');
    await user.type(screen.getByTestId('member-invite-name'), 'New Teammate');
    await user.selectOptions(screen.getByTestId('member-invite-role'), 'approver');
    await user.click(screen.getByTestId('member-invite'));

    expect(await screen.findByText('newbie@acme.test')).toBeInTheDocument();
    expect(screen.getByTestId('member-status-banner')).toHaveTextContent('newbie@acme.test');
    expect(screen.getByText('Invited')).toBeInTheDocument();
    expect(idempotencyKeys[0]).toMatch(/^member-invite-/);
  });

  it('AC2: updates a member role via member-role-save and surfaces last-owner 409 conflict', async () => {
    const user = userEvent.setup();
    const members = [
      {
        id: '01J00000000000000000ACME01',
        user_id: '01J00000000000000000ACME01',
        email: 'owner@acme.test',
        display_name: 'Acme Owner',
        role: 'owner',
        status: 'active',
        auth_type: 'oidc',
      },
      {
        id: '01J00000000000000000ACME03',
        user_id: '01J00000000000000000ACME03',
        email: 'member@acme.test',
        display_name: 'Acme Member',
        role: 'member',
        status: 'active',
        auth_type: 'oidc',
      },
    ];
    let patchKey = '';

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === `/api/v1/accounts/${ACME_ACCOUNT_ID}/members` && input.method === 'GET') {
        return new Response(JSON.stringify({ items: members }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (
        url.pathname === `/api/v1/accounts/${ACME_ACCOUNT_ID}/members/01J00000000000000000ACME03` &&
        input.method === 'PATCH'
      ) {
        patchKey = input.headers.get('Idempotency-Key') ?? '';
        const body = (await input.json()) as { role: string };
        members[1]!.role = body.role;
        return new Response(JSON.stringify(members[1]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (
        url.pathname === `/api/v1/accounts/${ACME_ACCOUNT_ID}/members/01J00000000000000000ACME01` &&
        input.method === 'PATCH'
      ) {
        return new Response(
          JSON.stringify({
            type: 'about:blank',
            title: 'Conflict',
            status: 409,
            code: 'last_owner',
            detail: 'Cannot demote the last owner of an organization.',
          }),
          { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
        );
      }
      return new Response('{}', { status: 404 });
    });

    renderMembersRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['member:read', 'member:admin'],
    });

    const rows = await screen.findAllByTestId('member-row');
    expect(rows).toHaveLength(2);

    const memberRow = rows[1]!;
    await user.selectOptions(within(memberRow).getByTestId('member-role-select'), 'admin');
    await user.click(within(memberRow).getByTestId('member-role-save'));

    expect(await screen.findByTestId('member-status-banner')).toHaveTextContent(
      'Updated member@acme.test to Admin.',
    );
    expect(patchKey).toMatch(/^member-role-/);

    const ownerRow = rows[0]!;
    await user.selectOptions(within(ownerRow).getByTestId('member-role-select'), 'member');
    await user.click(within(ownerRow).getByTestId('member-role-save'));

    expect(await screen.findByTestId('member-error-banner')).toHaveTextContent(
      'Cannot demote the last owner of an organization.',
    );
  });

  it('AC3: handles 403 error with retry and offline state without unhandled exception, plus member-remove confirm dialog', async () => {
    const user = userEvent.setup();
    let deleteCount = 0;
    let deleteKey = '';
    let getCount = 0;
    const members = [
      {
        id: '01J00000000000000000ACME03',
        user_id: '01J00000000000000000ACME03',
        email: 'member@acme.test',
        display_name: 'Acme Member',
        role: 'member',
        status: 'active',
        auth_type: 'oidc',
      },
    ];

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === `/api/v1/accounts/${ACME_ACCOUNT_ID}/members` && input.method === 'GET') {
        getCount += 1;
        if (getCount === 1) {
          return new Response(
            JSON.stringify({ title: 'Forbidden', status: 403, detail: 'Access denied' }),
            { status: 403, headers: { 'Content-Type': 'application/problem+json' } },
          );
        }
        return new Response(JSON.stringify({ items: members }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (
        url.pathname === `/api/v1/accounts/${ACME_ACCOUNT_ID}/members/01J00000000000000000ACME03` &&
        input.method === 'DELETE'
      ) {
        deleteCount += 1;
        deleteKey = input.headers.get('Idempotency-Key') ?? '';
        members.length = 0;
        return new Response(null, { status: 204 });
      }
      return new Response('{}', { status: 404 });
    });

    renderMembersRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['member:read', 'member:admin'],
    });

    // 403 renders error state with retry button and no unhandled exception.
    const retryBtn = await screen.findByTestId('members-retry');
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    await user.click(retryBtn);

    expect(await screen.findByText('member@acme.test')).toBeInTheDocument();

    // Opening remove opens confirmation dialog without deleting yet.
    await user.click(screen.getByTestId('member-remove'));
    expect(await screen.findByTestId('member-remove-confirm-dialog')).toBeInTheDocument();
    expect(deleteCount).toBe(0);

    // Cancelling closes dialog without deleting.
    await user.click(screen.getByTestId('member-remove-cancel'));
    await waitFor(() => {
      expect(screen.queryByTestId('member-remove-confirm-dialog')).not.toBeInTheDocument();
    });
    expect(deleteCount).toBe(0);

    // If DELETE fails (e.g. 409 last owner), the error renders inside the open confirm dialog.
    let failNextDelete = true;
    const prevImpl = stubFetch.getMockImplementation()!;
    stubFetch.mockImplementation(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (
        failNextDelete &&
        url.pathname === `/api/v1/accounts/${ACME_ACCOUNT_ID}/members/01J00000000000000000ACME03` &&
        input.method === 'DELETE'
      ) {
        failNextDelete = false;
        return new Response(
          JSON.stringify({
            status: 409,
            code: 'conflict',
            detail: 'cannot remove the last owner of an account',
          }),
          { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
        );
      }
      return prevImpl(input);
    });

    await user.click(screen.getByTestId('member-remove'));
    await user.click(await screen.findByTestId('member-remove-confirm'));
    const dialog = screen.getByTestId('member-remove-confirm-dialog');
    expect(await within(dialog).findByTestId('member-remove-error')).toHaveTextContent(
      'cannot remove the last owner of an account',
    );
    expect(screen.queryByTestId('member-error-banner')).not.toBeInTheDocument();

    // Confirming again succeeds, closes dialog, and removes member.
    await user.click(screen.getByTestId('member-remove-confirm'));

    await waitFor(() => {
      expect(screen.queryByText('member@acme.test')).not.toBeInTheDocument();
    });
    expect(deleteCount).toBe(1);
    expect(deleteKey).toMatch(/^member-remove-/);
    expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();

    // If DELETE returns 404 (already removed), dialog closes cleanly and list refreshes.
    members.push({
      id: '01J00000000000000000ACME99',
      user_id: '01J00000000000000000ACME99',
      email: 'gone@acme.test',
      display_name: 'Already Gone',
      role: 'member',
      status: 'active',
      auth_type: 'oidc',
    });
    stubFetch.mockImplementation(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === `/api/v1/accounts/${ACME_ACCOUNT_ID}/members` && input.method === 'GET') {
        return new Response(JSON.stringify({ items: members }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (
        url.pathname === `/api/v1/accounts/${ACME_ACCOUNT_ID}/members/01J00000000000000000ACME99` &&
        input.method === 'DELETE'
      ) {
        members.length = 0;
        return new Response(JSON.stringify({ status: 404, detail: 'member not found' }), {
          status: 404,
          headers: { 'Content-Type': 'application/problem+json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    cleanup();
    renderMembersRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['member:read', 'member:admin'],
    });
    expect(await screen.findByText('gone@acme.test')).toBeInTheDocument();
    await user.click(screen.getByTestId('member-remove'));
    await user.click(await screen.findByTestId('member-remove-confirm'));
    await waitFor(() => {
      expect(screen.queryByTestId('member-remove-confirm-dialog')).not.toBeInTheDocument();
    });
    expect(screen.getByTestId('member-status-banner')).toHaveTextContent('already removed');
  });

  it('AC4: gates admin controls for viewer@acme.test via getMyPermissions and AC6: renders all 5 screen states (loading, empty, error, ready, offline)', async () => {
    const user = userEvent.setup();
    let resolveFirst!: (res: Response) => void;
    let attempt = 0;

    const flakyFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === `/api/v1/accounts/${ACME_ACCOUNT_ID}/members`) {
        attempt += 1;
        if (attempt === 1) {
          return new Promise<Response>((resolve) => {
            resolveFirst = resolve;
          });
        }
        return new Response(
          JSON.stringify({
            items: [
              {
                id: '01J00000000000000000ACME04',
                user_id: '01J00000000000000000ACME04',
                email: 'viewer@acme.test',
                display_name: 'Acme Viewer',
                role: 'viewer',
                status: 'active',
                auth_type: 'oidc',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('{}', { status: 404 });
    });

    renderMembersRoute({
      fetch: flakyFetch as unknown as typeof globalThis.fetch,
      permissions: ['member:read'],
      user: VIEWER_USER,
    });

    // Loading state while initial query is pending.
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    await waitFor(() => {
      expect(resolveFirst).toBeTypeOf('function');
    });

    // Resolve first request as 503 error -> error state with retry button.
    act(() => {
      resolveFirst(
        new Response(
          JSON.stringify({ title: 'Server Error', status: 503, detail: 'Backend unavailable' }),
          { status: 503, headers: { 'Content-Type': 'application/problem+json' } },
        ),
      );
    });

    const retryBtn = await screen.findByTestId('members-retry');
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();

    // Viewer lacks member:admin so invite/role-save/remove are hidden.
    expect(screen.queryByTestId('member-invite')).not.toBeInTheDocument();

    // Retry transitions to ready state.
    await user.click(retryBtn);
    expect(await screen.findByText('viewer@acme.test')).toBeInTheDocument();
    expect(screen.getByTestId('member-role-readonly')).toHaveTextContent('Viewer');
    expect(screen.queryByTestId('member-role-save')).not.toBeInTheDocument();
    expect(screen.queryByTestId('member-remove')).not.toBeInTheDocument();

    // Offline event switches to offline state.
    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });
    expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
  });

  it('CR-030 AC2: renders Org summary, shared bots, inherited policy rules, edits org details, and toggles member display name <-> raw ID', async () => {
    const user = userEvent.setup();
    let orgName = 'Acme Robotics';

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === `/api/v1/accounts/${ACME_ACCOUNT_ID}/members` && input.method === 'GET') {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: '01J00000000000000000ACME01',
                user_id: '01J00000000000000000ACME01',
                email: 'owner@acme.test',
                display_name: 'Acme Owner',
                role: 'owner',
                status: 'active',
                auth_type: 'oidc',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === `/api/v1/accounts/${ACME_ACCOUNT_ID}/summary` && input.method === 'GET') {
        return new Response(
          JSON.stringify({
            account: {
              id: ACME_ACCOUNT_ID,
              name: orgName,
              slug: 'acme',
              plan_id: 'pro',
              kind: 'org',
              membership_type: 'member',
            },
            account_kind: 'org',
            membership_type: 'member',
            member_count: 5,
            bot_count: 1,
            channel_count: 2,
            connector_count: 1,
            rule_count: 1,
            shared_bots: [
              {
                id: '01J00000000000000000B0T001',
                name: 'Atlas',
                description: 'Executive assistant bot',
                approval_mode: 'ask_before_acting',
              },
            ],
            policy_rules: [
              {
                id: '01J00000000000000000PRL001',
                scope: 'account',
                rule_id: 'acme.send.ask',
                when_cel: 'action.kind == "send"',
                then: 'ask',
                reason: 'Require org manager approval before sending mail',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === `/api/v1/accounts/${ACME_ACCOUNT_ID}` && input.method === 'PATCH') {
        const body = (await input.json()) as { name?: string };
        orgName = body.name ?? orgName;
        return new Response(
          JSON.stringify({
            id: ACME_ACCOUNT_ID,
            name: orgName,
            slug: 'acme',
            plan_id: 'pro',
            kind: 'org',
            membership_type: 'member',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    });

    renderMembersRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['member:read', 'member:admin', 'account:admin'],
    });

    await waitFor(() => {
      expect(screen.getByTestId('org-details-card')).toBeInTheDocument();
    });

    expect(screen.getByTestId('org-kind-badge')).toHaveTextContent('Organization · Shared Team');
    expect(screen.getByTestId('org-resources-panel')).toHaveTextContent('Atlas');
    expect(screen.getByTestId('org-rules-panel')).toHaveTextContent('acme.send.ask');

    // Member display name reveals raw ID on click and reverts on outside click (CR-032).
    const memberLabel = screen.getByTestId('member-display-name-01J00000000000000000ACME01');
    expect(memberLabel).toHaveTextContent('Acme Owner');
    expect(memberLabel).toHaveAttribute('title', 'ID: 01J00000000000000000ACME01');
    await user.click(memberLabel);
    expect(memberLabel).toHaveTextContent('01J00000000000000000ACME01');
    await user.click(screen.getByTestId('member-invite-email'));
    expect(memberLabel).toHaveTextContent('Acme Owner');

    // Edit organization name via PATCH /api/v1/accounts/{accountId}.
    await user.click(screen.getByTestId('org-details-edit'));
    const orgInput = screen.getByTestId('org-details-name');
    expect(orgInput.style.paddingLeft).toBe('14px');
    expect(orgInput.style.paddingRight).toBe('14px');
    await user.clear(orgInput);
    await user.type(orgInput, 'Acme Robotics Team');
    await user.click(screen.getByTestId('org-details-save'));

    await waitFor(() => {
      expect(screen.getByTestId('org-details-display-name')).toHaveTextContent('Acme Robotics Team');
    });
  });
});
