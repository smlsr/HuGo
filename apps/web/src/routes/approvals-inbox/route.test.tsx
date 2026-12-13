import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  ApiClientProvider,
  AuthProvider,
  createAuthController,
  createHugoApiClient,
  createMemoryTokenStore,
  type AuthUser,
  type PermissionCheck,
} from '../../app';
import { ApprovalsInboxScreen } from './route';

const OWNER_USER: AuthUser = {
  id: '01J0SEED00000000000000U001',
  email: 'owner@acme.test',
  name: 'Acme Owner',
  accountId: '01J0000000000000000000ACME',
};

const VIEWER_USER: AuthUser = {
  id: '01J0SEED00000000000000U004',
  email: 'viewer@acme.test',
  name: 'Acme Viewer',
  accountId: '01J0000000000000000000ACME',
};

const OWNER_PERMS: readonly PermissionCheck[] = [
  { obj: 'approval', act: 'read' },
  { obj: 'approval', act: 'answer' },
  { obj: 'bot', act: 'read' },
];

const VIEWER_PERMS: readonly PermissionCheck[] = [
  { obj: 'approval', act: 'read' },
  { obj: 'bot', act: 'read' },
];

const SEEDED_BOTS = [
  { id: '01J0SEED0000000000000B0T01', name: 'atlas' },
  { id: '01J0SEED0000000000000B0T02', name: 'scout' },
];

const SAMPLE_APPROVALS = [
  {
    id: '01J0SEED000000000000APR001',
    kind: 'send',
    summary: 'Send Q3 summary email to ops@acme.test',
    status: 'open',
    detail: {
      bot_id: '01J0SEED0000000000000B0T01',
      conversation_id: '01J0SEED000000000000C0NV01',
      tool: 'email__send',
    },
  },
  {
    id: '01J0SEED000000000000APR010',
    kind: 'send',
    summary: 'Send Q3 summary email to finance@acme.test',
    status: 'open',
    detail: {
      bot_id: '01J0SEED0000000000000B0T01',
      conversation_id: '01J0SEED000000000000C0NV01',
      tool: 'email__send',
    },
  },
  {
    id: '01J0SEED000000000000APR002',
    kind: 'pay',
    summary: 'Charge $49.00 USD on Acme card',
    status: 'open',
    detail: {
      bot_id: '01J0SEED0000000000000B0T02',
      conversation_id: '01J0SEED000000000000C0NV02',
      tool: 'billing__charge',
    },
  },
];

function renderInbox(options: {
  fetchImpl: (input: Request) => Promise<Response>;
  permissions?: readonly PermissionCheck[];
  user?: AuthUser;
  onNavigate?: (to: string) => void;
}) {
  const bundle = createHugoApiClient({ fetch: options.fetchImpl, allowCookieRefresh: false });
  const auth = createAuthController({
    apiClient: bundle.client,
    tokenStore: createMemoryTokenStore(),
    initialState: {
      status: 'authenticated',
      user: options.user ?? OWNER_USER,
      permissions: new Set(
        (options.permissions ?? OWNER_PERMS).map((p) => `${p.obj}:${p.act}`),
      ),
      permissionsLoaded: true,
    },
  });
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider bundle={bundle}>
        <AuthProvider controller={auth} autoLoad={false}>
          <ApprovalsInboxScreen onNavigate={options.onNavigate} />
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

describe('WEB-APPROVALS-INBOX (S10) approvals inbox', () => {
  it('AC1: supports all five screen states (loading, empty, error with retry, ready, offline) with text status labels', async () => {
    const user = userEvent.setup();

    // 1. Loading -> Empty
    let resolveApprovals!: (res: Response) => void;
    const pendingFetch = vi.fn(
      (req: Request) =>
        new Promise<Response>((resolve) => {
          const url = new URL(req.url, 'http://localhost');
          if (url.pathname === '/api/v1/approvals') {
            resolveApprovals = resolve;
            return;
          }
          resolve(new Response(JSON.stringify({ items: SEEDED_BOTS }), { status: 200 }));
        }),
    );

    const { unmount } = renderInbox({ fetchImpl: pendingFetch });
    expect(screen.getByTestId('screen-approvals')).toBeInTheDocument();
    expect(screen.getByTestId('screen-approvals-inbox')).toBeInTheDocument();
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();

    await act(async () => {
      resolveApprovals(
        new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      );
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
    unmount();

    // 2. Error -> Retry -> Ready
    let attempts = 0;
    const flakyFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots') {
        return new Response(JSON.stringify({ items: SEEDED_BOTS }), { status: 200 });
      }
      if (url.pathname === '/api/v1/approvals') {
        attempts += 1;
        if (attempts === 1) {
          return new Response(JSON.stringify({ detail: 'Inbox upstream timeout' }), {
            status: 500,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        return new Response(JSON.stringify({ items: SAMPLE_APPROVALS }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    const { unmount: unmountFlaky } = renderInbox({ fetchImpl: flakyFetch });
    const retryBtn = await screen.findByTestId('inbox-retry');
    expect(screen.getByText('Inbox upstream timeout')).toBeInTheDocument();
    await user.click(retryBtn);
    expect(await screen.findAllByTestId('inbox-row')).toHaveLength(3);
    expect(screen.getByText('3 open approvals')).toBeInTheDocument();
    unmountFlaky();

    // 3. Offline
    Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
    const offlineFetch = vi.fn(async () =>
      new Response(JSON.stringify({ code: 'bot_offline', detail: 'Offline' }), {
        status: 503,
        headers: { 'Content-Type': 'application/json' },
      }),
    );
    renderInbox({ fetchImpl: offlineFetch });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });

  it('AC2: exercises inbox-filter-bot, inbox-row (opens approval card), and inbox-bulk-allow (answers identical actions only)', async () => {
    const user = userEvent.setup();
    const answeredIds: string[] = [];
    const idempotencyKeys: string[] = [];
    const navigated: string[] = [];

    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots') {
        return new Response(JSON.stringify({ items: SEEDED_BOTS }), { status: 200 });
      }
      if (url.pathname === '/api/v1/approvals') {
        const remaining = SAMPLE_APPROVALS.filter((item) => !answeredIds.includes(item.id));
        return new Response(JSON.stringify({ items: remaining }), { status: 200 });
      }
      const match = /^\/api\/v1\/approvals\/([^/]+)\/answer$/.exec(url.pathname);
      if (match) {
        const id = match[1]!;
        answeredIds.push(id);
        idempotencyKeys.push(req.headers.get('Idempotency-Key') ?? '');
        return new Response(JSON.stringify({ id, status: 'answered', answer: 'allow_once' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    renderInbox({ fetchImpl: stubFetch, onNavigate: (to) => navigated.push(to) });

    // Wait for all 3 rows
    expect(await screen.findAllByTestId('inbox-row')).toHaveLength(3);

    // 1. Filter by bot (`inbox-filter-bot`) -> scout has 1 row
    const botSelect = screen.getByTestId('inbox-filter-bot');
    await user.selectOptions(botSelect, '01J0SEED0000000000000B0T02');
    expect(screen.getAllByTestId('inbox-row')).toHaveLength(1);
    expect(screen.getByTestId('inbox-row')).toHaveTextContent('Charge $49.00 USD on Acme card');

    // Click `inbox-row` to open its card detail + test link to conversation
    await user.click(screen.getByTestId('inbox-row'));
    expect(await screen.findByTestId('approval-card')).toBeInTheDocument();
    await user.click(screen.getByTestId('inbox-open-conversation'));
    expect(navigated[0]).toContain('/bots/01J0SEED0000000000000B0T02/c/01J0SEED000000000000C0NV02#card=');

    // Switch back to All bots -> 3 rows; bulk allow targets the 2 identical `send::email__send` rows only!
    await user.selectOptions(botSelect, 'all');
    expect(screen.getAllByTestId('inbox-row')).toHaveLength(3);

    const bulkBtn = screen.getByTestId('inbox-bulk-allow');
    expect(bulkBtn).toHaveTextContent('Bulk allow identical (2)');
    await user.click(bulkBtn);

    expect(await screen.findByTestId('inbox-bulk-result')).toHaveTextContent(
      'Allowed 2 identical actions.',
    );
    expect(answeredIds).toEqual([
      '01J0SEED000000000000APR001',
      '01J0SEED000000000000APR010',
    ]);
    expect(idempotencyKeys[0]).toMatch(/^inbox-answer-/);
    expect(idempotencyKeys[0]).not.toBe(idempotencyKeys[1]);

    // After refetch, only the non-identical pay row remains!
    await waitFor(() => {
      expect(screen.getAllByTestId('inbox-row')).toHaveLength(1);
    });
  });

  it('AC3: surfaces 403 error on inbox-bulk-allow cleanly without throwing unhandled exceptions', async () => {
    const user = userEvent.setup();
    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots') {
        return new Response(JSON.stringify({ items: SEEDED_BOTS }), { status: 200 });
      }
      if (url.pathname === '/api/v1/approvals') {
        return new Response(JSON.stringify({ items: [SAMPLE_APPROVALS[0]] }), { status: 200 });
      }
      if (url.pathname.endsWith('/answer')) {
        return new Response(
          JSON.stringify({ code: 'forbidden', detail: 'Not allowed to answer approvals.' }),
          { status: 403, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('{}', { status: 404 });
    });

    renderInbox({ fetchImpl: stubFetch });
    await screen.findAllByTestId('inbox-row');
    await user.click(screen.getByTestId('inbox-bulk-allow'));
    expect(await screen.findByTestId('inbox-bulk-error')).toHaveTextContent(
      'Not allowed to answer approvals.',
    );
  });

  it('AC4: viewer@acme.test sees view-only badge and cannot click inbox-bulk-allow or answer buttons', async () => {
    const user = userEvent.setup();
    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots') {
        return new Response(JSON.stringify({ items: SEEDED_BOTS }), { status: 200 });
      }
      if (url.pathname === '/api/v1/approvals') {
        return new Response(JSON.stringify({ items: [SAMPLE_APPROVALS[0]] }), { status: 200 });
      }
      return new Response('{}', { status: 404 });
    });

    renderInbox({
      fetchImpl: stubFetch,
      user: VIEWER_USER,
      permissions: VIEWER_PERMS,
    });

    expect(await screen.findByTestId('inbox-readonly-pill')).toHaveTextContent('View-only');
    expect(screen.getByTestId('inbox-bulk-allow')).toBeDisabled();

    await user.click(await screen.findByTestId('inbox-row'));
    expect(await screen.findByTestId('approval-allow-once')).toBeDisabled();
    expect(screen.getByTestId('approval-deny')).toBeDisabled();
  });

  it('AC6: renders error state with retry into empty inbox state and visible status text', async () => {
    const user = userEvent.setup();
    let failFirst = true;
    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots') {
        return new Response(JSON.stringify({ items: SEEDED_BOTS }), { status: 200 });
      }
      if (url.pathname === '/api/v1/approvals') {
        if (failFirst) {
          failFirst = false;
          return new Response(JSON.stringify({ detail: 'Inbox query failed.' }), { status: 500 });
        }
        return new Response(JSON.stringify({ items: [] }), { status: 200 });
      }
      return new Response('{}', { status: 404 });
    });

    const { container } = renderInbox({ fetchImpl: stubFetch });
    const retryBtn = await screen.findByTestId('inbox-retry');
    expect(container.querySelector('[data-state="error"]')).toBeInTheDocument();
    await user.click(retryBtn);
    await waitFor(() => {
      expect(container.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
  });

  it('AC2 (CR-032): renders human-readable display names instead of raw opaque IDs and reveals ID on click', async () => {
    const user = userEvent.setup();
    const opaqueApprovalId = '01J0SEED0000000000000APR01';
    const opaqueBotId = '01J0SEED0000000000000B0T01';
    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots') {
        return new Response(
          JSON.stringify({ items: [{ id: opaqueBotId, name: 'Atlas', status: 'online' }] }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/approvals') {
        return new Response(
          JSON.stringify({
            items: [
              {
                ...SAMPLE_APPROVALS[0],
                id: opaqueApprovalId,
                bot_id: opaqueBotId,
                bot_name: 'Atlas',
              },
            ],
          }),
          { status: 200 },
        );
      }
      return new Response('{}', { status: 404 });
    });

    const { container } = renderInbox({ fetchImpl: stubFetch });
    const row = await screen.findByTestId('inbox-row');
    expect(row).toHaveTextContent('Atlas');
    expect(row).not.toHaveTextContent(opaqueBotId);

    const botEntity = container.querySelector(`[data-entity-id="${opaqueBotId}"]`) as HTMLElement;
    expect(botEntity).toBeInTheDocument();
    expect(botEntity).toHaveTextContent('Atlas');
    expect(botEntity).not.toHaveTextContent(opaqueBotId);

    await user.click(botEntity);
    expect(botEntity).toHaveAttribute('data-id-pinned', 'true');
    expect(botEntity).toHaveTextContent(opaqueBotId);

    await user.keyboard('{Escape}');
    expect(botEntity).toHaveAttribute('data-id-pinned', 'false');
    expect(botEntity).toHaveTextContent('Atlas');
  });
});
