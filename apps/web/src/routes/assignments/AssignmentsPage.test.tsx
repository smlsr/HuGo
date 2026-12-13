import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it } from 'vitest';
import type { components } from '@hugo/api-client-ts';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import { AuthProvider, createAuthController, toPermissionSet, type PermissionCheck } from '../../app/auth';
import { AssignmentsPage } from './AssignmentsPage';

type Assignment = components['schemas']['Assignment'];
type AssignmentListResponse = components['schemas']['AssignmentListResponse'];

const SEEDED_ASSIGNMENTS: Assignment[] = [
  {
    id: '01JASSIGNROOT0000000000001',
    root_id: '01JASSIGNROOT0000000000001',
    root_run_id: '01JRUN00000000000000000001',
    depth: 0,
    origin: 'person',
    policy_mode: 'ask',
    tainted: false,
    requester: { kind: 'person', id: 'owner@acme.test', approval_mode: 'ask' },
    assignee: { kind: 'bot', id: '01JBOTATLAS000000000000001', bot_id: 'atlas' },
    brief: 'Compile Q4 vendor renewal brief',
    mode: 'work',
    status: 'working',
    payload: { quarter: 'Q4', vendors: ['acme-cloud'] },
    artifact_refs: [
      {
        blob_id: '01JBLOB0000000000000000001',
        sha256: 'abc123',
        filename: 'renewal-inputs.csv',
        mime_type: 'text/csv',
      },
    ],
    delegated_by_user_id: '01JUSEROWNER00000000000001',
    routed_device_id: '01JDEVHOST0000000000000001',
  },
  {
    id: '01JASSIGNCHILD000000000002',
    root_id: '01JASSIGNROOT0000000000001',
    parent_id: '01JASSIGNROOT0000000000001',
    root_run_id: '01JRUN00000000000000000001',
    depth: 1,
    origin: 'outside',
    policy_mode: 'ask',
    tainted: true,
    requester: { kind: 'bot', id: '01JBOTATLAS000000000000001', bot_id: 'atlas' },
    assignee: { kind: 'bot', id: '01JBOTLEDGER00000000000002', bot_id: 'ledger' },
    brief: 'Verify vendor invoice totals from email',
    mode: 'consult',
    status: 'waiting',
    payload: { invoice_id: 'INV-9901' },
    result_artifacts: [
      {
        blob_id: '01JBLOB0000000000000000002',
        sha256: 'def456',
        filename: 'invoice-check.json',
        mime_type: 'application/json',
      },
    ],
  },
  {
    id: '01JASSIGNDONE0000000000003',
    root_id: '01JASSIGNDONE0000000000003',
    depth: 0,
    origin: 'routine',
    policy_mode: 'auto',
    tainted: false,
    requester: { kind: 'routine', id: '01JROUTINE0000000000000001' },
    assignee: { kind: 'bot', id: '01JBOTATLAS000000000000001', bot_id: 'atlas' },
    brief: 'Send weekly KPI digest',
    mode: 'notify',
    status: 'done',
    payload: { channel: '#ops' },
  },
];

function buildBoardResponse(items: Assignment[]): AssignmentListResponse {
  return {
    items,
    columns: {
      open: items.filter((a) => a.status === 'open'),
      working: items.filter((a) => a.status === 'working'),
      waiting: items.filter((a) => a.status === 'waiting'),
      done: items.filter((a) => a.status === 'done'),
      failed: items.filter((a) => a.status === 'failed'),
      cancelled: items.filter((a) => a.status === 'cancelled'),
    },
  };
}

function renderAssignments({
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
          <AssignmentsPage />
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

describe('CAP-A2A-WEB S31 AssignmentsPage', () => {
  it('AC1: owner filters by status, opens delegation tree detail drawer, and cancels active assignment', async () => {
    const user = userEvent.setup();
    const state = SEEDED_ASSIGNMENTS.map((a) => ({ ...a }));
    const cancelledHeaders: string[] = [];

    const stubFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const parsed = new URL(url, 'http://localhost');

      if (parsed.pathname === '/api/v1/assignments' && method === 'GET') {
        const statusParam = parsed.searchParams.get('status');
        const filtered = statusParam ? state.filter((a) => a.status === statusParam) : state;
        return new Response(JSON.stringify(buildBoardResponse(filtered)), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      const detailMatch = /^\/api\/v1\/assignments\/([^/]+)$/.exec(parsed.pathname);
      if (detailMatch && method === 'GET') {
        const found = state.find((a) => a.id === detailMatch[1]);
        return new Response(JSON.stringify(found), {
          status: found ? 200 : 404,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      const cancelMatch = /^\/api\/v1\/assignments\/([^/]+)\/cancel$/.exec(parsed.pathname);
      if (cancelMatch && method === 'POST') {
        const hdr =
          input instanceof Request
            ? input.headers.get('Idempotency-Key')
            : new Headers(init?.headers).get('Idempotency-Key');
        if (hdr) {
          cancelledHeaders.push(hdr);
        }
        const idx = state.findIndex((a) => a.id === cancelMatch[1]);
        state[idx] = { ...state[idx]!, status: 'cancelled' };
        return new Response(JSON.stringify(state[idx]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    };

    renderAssignments({
      permissions: [
        { obj: 'assignment', act: 'read' },
        { obj: 'assignment', act: 'write' },
      ],
      customFetch: stubFetch,
    });

    expect(await screen.findByText('Compile Q4 vendor renewal brief')).toBeInTheDocument();

    // Open row detail drawer (`assignment-row`) and verify delegation tree, payload, artifacts, taint, audit trail
    const rows = screen.getAllByTestId('assignment-row');
    await user.click(rows[1]!);

    expect(await screen.findByTestId('assignment-delegation-tree')).toHaveTextContent(
      '01JASSIGNROOT0000000000001',
    );
    expect(screen.getByTestId('assignment-delegation-tree')).toHaveTextContent(
      '01JASSIGNCHILD000000000002',
    );
    expect(screen.getByTestId('assignment-payload')).toHaveTextContent('INV-9901');
    expect(screen.getByTestId('assignment-artifacts')).toHaveTextContent('invoice-check.json');
    expect(screen.getByTestId('assignment-audit-trail')).toHaveTextContent('bot:01JBOTLEDGER00000000000002');
    expect(screen.getByTestId('assignment-detail-drawer')).toHaveTextContent('Tainted');

    // Filter by status (`assignment-filter-status`)
    await user.selectOptions(screen.getByTestId('assignment-filter-status'), 'working');
    await waitFor(() => {
      expect(screen.getByText('Compile Q4 vendor renewal brief')).toBeInTheDocument();
      expect(screen.queryByText('Send weekly KPI digest')).not.toBeInTheDocument();
    });

    // Cancel active assignment (`assignment-cancel` -> confirm)
    await user.click(screen.getByTestId('assignment-cancel'));
    await user.click(screen.getByTestId('assignment-cancel-confirm'));

    expect(await screen.findByTestId('assignment-action-banner')).toHaveTextContent(
      'Assignment 01JASSIGNROOT0000000000001 cancelled.',
    );
    expect(cancelledHeaders.length).toBe(1);
    expect(cancelledHeaders[0]).toMatch(/^assignment-cancel-/);
  });

  it('AC2: viewer@acme.test without assignment:write sees assignment-cancel hidden', async () => {
    const stubFetch: typeof fetch = async () =>
      new Response(JSON.stringify(buildBoardResponse(SEEDED_ASSIGNMENTS)), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });

    renderAssignments({
      permissions: [{ obj: 'assignment', act: 'read' }],
      customFetch: stubFetch,
    });

    expect(await screen.findByText('Compile Q4 vendor renewal brief')).toBeInTheDocument();
    expect(screen.queryByTestId('assignment-cancel')).not.toBeInTheDocument();
  });

  it('AC3: renders all 5 screen states (loading, empty, error, ready, offline)', async () => {
    // 1. Loading
    let resolvePending: (res: Response) => void = () => {};
    const pendingFetch: typeof fetch = () =>
      new Promise<Response>((resolve) => {
        resolvePending = resolve;
      });
    const loadingView = renderAssignments({
      permissions: [{ obj: 'assignment', act: 'read' }],
      customFetch: pendingFetch,
    });
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    await act(async () => {
      resolvePending(
        new Response(JSON.stringify(buildBoardResponse([])), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      );
    });
    // 2. Empty
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
    loadingView.unmount();

    // 3. Error
    const errorView = renderAssignments({
      permissions: [{ obj: 'assignment', act: 'read' }],
      customFetch: async () =>
        new Response(JSON.stringify({ detail: 'Backend unavailable' }), { status: 500 }),
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    });
    errorView.unmount();

    // 4. Offline
    Object.defineProperty(window.navigator, 'onLine', { configurable: true, value: false });
    renderAssignments({
      permissions: [{ obj: 'assignment', act: 'read' }],
      customFetch: async () =>
        new Response(JSON.stringify(buildBoardResponse(SEEDED_ASSIGNMENTS)), { status: 200 }),
    });
    expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
  });

  it('Bugbot R1 #14: fetches full paginated root_id delegation tree without status filter even when board is filtered', async () => {
    const user = userEvent.setup();
    const treeRequests: string[] = [];
    const grandchild: Assignment = {
      id: '01JASSIGNGRANDCHILD0000004',
      root_id: '01JASSIGNROOT0000000000001',
      parent_id: '01JASSIGNCHILD000000000002',
      root_run_id: '01JRUN00000000000000000001',
      depth: 2,
      origin: 'routine',
      policy_mode: 'auto',
      tainted: false,
      requester: { kind: 'bot', id: '01JBOTLEDGER00000000000002', bot_id: 'ledger' },
      assignee: { kind: 'bot', id: '01JBOTARCHIVE0000000000003', bot_id: 'archive' },
      brief: 'Archive reconciled vendor ledger',
      mode: 'notify',
      status: 'done',
    };

    const stubFetch: typeof fetch = async (input) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const parsed = new URL(url, 'http://localhost');

      if (parsed.pathname === '/api/v1/assignments') {
        const rootId = parsed.searchParams.get('root_id');
        if (rootId) {
          treeRequests.push(parsed.search);
          const cursor = parsed.searchParams.get('cursor');
          if (!cursor) {
            return new Response(
              JSON.stringify({
                ...buildBoardResponse([SEEDED_ASSIGNMENTS[0]!, SEEDED_ASSIGNMENTS[1]!]),
                next_cursor: 'page-2',
              }),
              { status: 200, headers: { 'Content-Type': 'application/json' } },
            );
          }
          return new Response(JSON.stringify(buildBoardResponse([grandchild])), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        const statusParam = parsed.searchParams.get('status');
        const filtered = statusParam
          ? SEEDED_ASSIGNMENTS.filter((a) => a.status === statusParam)
          : SEEDED_ASSIGNMENTS;
        return new Response(JSON.stringify(buildBoardResponse(filtered)), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      const detailMatch = /^\/api\/v1\/assignments\/([^/]+)$/.exec(parsed.pathname);
      if (detailMatch) {
        const found = SEEDED_ASSIGNMENTS.find((a) => a.id === detailMatch[1]);
        return new Response(JSON.stringify(found), {
          status: found ? 200 : 404,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    };

    renderAssignments({
      permissions: [{ obj: 'assignment', act: 'read' }],
      customFetch: stubFetch,
    });

    await screen.findByText('Compile Q4 vendor renewal brief');
    await user.selectOptions(screen.getByTestId('assignment-filter-status'), 'working');
    const row = await screen.findByTestId('assignment-row');
    await user.click(row);

    const tree = await screen.findByTestId('assignment-delegation-tree');
    await waitFor(() => {
      expect(tree).toHaveTextContent('01JASSIGNROOT0000000000001');
      expect(tree).toHaveTextContent('01JASSIGNCHILD000000000002');
      expect(tree).toHaveTextContent('01JASSIGNGRANDCHILD0000004');
    });
    expect(treeRequests.length).toBe(2);
    expect(treeRequests[0]).toContain('root_id=01JASSIGNROOT0000000000001');
    expect(treeRequests[0]).toContain('include_closed=true');
    expect(treeRequests[0]).toContain('limit=200');
    expect(treeRequests[0]).not.toContain('status=');
    expect(treeRequests[1]).toContain('cursor=page-2');
  });
});
