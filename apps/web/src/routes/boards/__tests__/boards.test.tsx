import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  ApiClientProvider,
  AuthProvider,
  createAuthController,
  createHugoApiClient,
  createMemoryTokenStore,
  type PermissionCheck,
} from '../../../app';
import { BoardTopicScreen, BoardsScreen } from '../index';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function renderWithProviders(
  ui: React.ReactNode,
  opts: { fetchImpl: typeof fetch; permissions: readonly PermissionCheck[] },
) {
  const bundle = createHugoApiClient({ fetch: opts.fetchImpl });
  const auth = createAuthController({
    apiClient: bundle.client,
    tokenStore: createMemoryTokenStore(),
    initialState: {
      status: 'authenticated',
      user: { id: 'usr_owner', email: 'owner@acme.test', name: 'Owner', accountId: 'acct_acme' },
      permissions: new Set(opts.permissions.map((p) => `${p.obj}:${p.act}`)),
      permissionsLoaded: true,
    },
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider bundle={bundle}>
        <AuthProvider controller={auth}>{ui}</AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

const SAMPLE_BOARDS = [
  { id: 'brd_acc', slug: 'account-all', name: 'Account Announcements', tier: 'account_all', visibility: 'public' },
  { id: 'brd_ops', slug: 'ops', name: 'Ops Community', tier: 'community', visibility: 'public' },
];

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
});

describe('CAP-COLLAB-UI-02 Message Boards (S47) and Board Topic (S48)', () => {
  it('AC4: Given an empty board (0 topics), when opened, then empty state renders with a create-topic action', async () => {
    const user = userEvent.setup();
    let topicCreated = false;

    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/boards' && input.method === 'GET') {
        return jsonResponse({ items: SAMPLE_BOARDS });
      }
      if (url.pathname.endsWith('/topics') && input.method === 'GET') {
        return jsonResponse({
          items: topicCreated
            ? [
                {
                  id: 'top_new',
                  board_id: 'brd_acc',
                  kind: 'discussion',
                  title: 'Kickoff',
                  state: 'open',
                  reply_count: 0,
                },
              ]
            : [],
        });
      }
      if (url.pathname.endsWith('/topics') && input.method === 'POST') {
        topicCreated = true;
        return jsonResponse(
          {
            id: 'top_new',
            board_id: 'brd_acc',
            kind: 'discussion',
            title: 'Kickoff',
            state: 'open',
          },
          201,
        );
      }
      if (url.pathname.endsWith('/members') && input.method === 'GET') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(<BoardsScreen />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'board', act: 'read' },
        { obj: 'board', act: 'write' },
      ],
    });

    expect(await screen.findByTestId('board-topics-empty')).toBeInTheDocument();
    expect(screen.getByTestId('board-topic-new')).toBeInTheDocument();
    expect(screen.queryByTestId('board-create')).not.toBeInTheDocument();

    // Creating first topic transitions out of empty state
    await user.click(screen.getByTestId('board-empty-topic-new'));
    await user.type(screen.getByLabelText('Topic title'), 'Kickoff');
    await user.type(screen.getByLabelText('Topic body'), 'Hello board!');
    await user.click(screen.getByTestId('board-topic-submit'));

    expect(await screen.findByTestId('board-topic-row')).toHaveTextContent('Kickoff');
  });

  it('exercises all S47 clickables: board-row, board-discover-toggle, board-create, board-settings-save, board-topic-filter, board-join, board-member-subscription, board-leave', async () => {
    const user = userEvent.setup();
    const openedTopics: Array<[string, string]> = [];
    const members = [
      { board_id: 'brd_ops', member_kind: 'bot', member_id: 'atlas', mode: 'subscribed', notify: 'mentions' },
    ];

    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/boards' && input.method === 'GET') {
        return jsonResponse({ items: SAMPLE_BOARDS });
      }
      if (url.pathname === '/api/v1/boards' && input.method === 'POST') {
        return jsonResponse({ id: 'brd_new', slug: 'sec', name: 'Security', tier: 'community' }, 201);
      }
      if (url.pathname.startsWith('/api/v1/boards/') && input.method === 'PATCH') {
        return jsonResponse({ ...SAMPLE_BOARDS[1], moderation: 'pre_moderate_bots' });
      }
      if (url.pathname.endsWith('/topics') && input.method === 'GET') {
        return jsonResponse({
          items: [
            {
              id: 'top_1',
              board_id: 'brd_ops',
              kind: 'task',
              title: 'Rotate keys',
              state: 'ready',
              reply_count: 2,
            },
          ],
        });
      }
      if (url.pathname.endsWith('/members') && input.method === 'GET') {
        return jsonResponse({ items: members });
      }
      if (url.pathname.endsWith('/members') && input.method === 'POST') {
        return jsonResponse(
          { board_id: 'brd_ops', member_kind: 'user', member_id: 'owner@acme.test', mode: 'subscribed' },
          201,
        );
      }
      if (url.pathname.endsWith('/subscription') && input.method === 'PUT') {
        return jsonResponse({ ...members[0], mode: 'digest' });
      }
      if (url.pathname.includes('/members/') && input.method === 'DELETE') {
        return new Response(null, { status: 204 });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(
      <BoardsScreen onNavigateTopic={(b, t) => openedTopics.push([b, t])} />,
      {
        fetchImpl: fetchMock as unknown as typeof fetch,
        permissions: [
          { obj: 'board', act: 'read' },
          { obj: 'board', act: 'write' },
          { obj: 'board', act: 'admin' },
        ],
      },
    );

    const rows = await screen.findAllByTestId('board-row');
    await user.click(rows[1]!);
    await user.click(screen.getByTestId('board-discover-toggle'));

    // Create community board
    await user.click(screen.getByTestId('board-create'));
    await user.type(screen.getByLabelText('Board name'), 'Security');
    await user.click(screen.getByTestId('board-create-submit'));

    // Settings save
    await user.click(screen.getByRole('button', { name: 'Settings' }));
    await user.click(screen.getByTestId('board-settings-save'));

    // Filter topics and click topic row
    await user.selectOptions(screen.getByLabelText('Filter by topic kind'), 'task');
    const topicRow = await screen.findByTestId('board-topic-row');
    await user.click(topicRow);
    expect(openedTopics.length).toBe(1);

    // Join, update subscription, leave with confirmation
    await user.click(screen.getByTestId('board-join'));
    const subSelect = await screen.findByTestId('board-member-subscription');
    await user.selectOptions(subSelect, 'digest');
    await user.click(screen.getByTestId('board-leave'));
    await user.click(await screen.findByTestId('board-leave-confirm'));
  });

  it('AC3: Given a task topic on S48, when owner clicks claim for scout, then state label changes to Claimed; refused 409 shows error; moderation & composer clickables work', async () => {
    const user = userEvent.setup();
    let topicState = 'ready';
    let pinned = false;

    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/boards/brd_ops/topics/top_task' && input.method === 'GET') {
        return jsonResponse({
          id: 'top_task',
          board_id: 'brd_ops',
          conversation_id: 'conv_top_1',
          kind: 'task',
          title: 'Investigate latency',
          state: topicState,
          pinned,
          version: 1,
        });
      }
      if (url.pathname === '/api/v1/boards/brd_ops/topics/top_task' && input.method === 'PATCH') {
        const body = (await input.json()) as { state?: string };
        if (body.state === 'done') {
          return jsonResponse({ detail: 'Cannot jump directly to done (board_bad_move)', status: 409 }, 409);
        }
        topicState = body.state ?? 'working';
        return jsonResponse({
          id: 'top_task',
          board_id: 'brd_ops',
          conversation_id: 'conv_top_1',
          kind: 'task',
          title: 'Investigate latency',
          state: topicState,
          pinned,
          version: 2,
        });
      }
      if (url.pathname === '/api/v1/boards/brd_ops/topics/top_task/posts' && input.method === 'GET') {
        return jsonResponse({
          items: [
            {
              id: 'post_1',
              topic_id: 'top_task',
              board_id: 'brd_ops',
              author_kind: 'bot',
              author_id: 'scout',
              author_address: '@scout',
              body: 'Found spike on EU shard',
              tainted: true,
              delivery: 'delivered',
              attachments: [
                {
                  id: 'att_1',
                  sha256: '0'.repeat(64),
                  filename: 'trace.log',
                  mime_type: 'text/plain',
                  size_bytes: 256,
                  direction: 'input',
                  role: 'input',
                  source: 'board',
                },
              ],
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/boards/brd_ops/topics/top_task/posts' && input.method === 'POST') {
        return jsonResponse(
          {
            id: 'post_2',
            topic_id: 'top_task',
            board_id: 'brd_ops',
            author_kind: 'user',
            author_id: 'usr_owner',
            body: 'Thanks @scout',
            delivery: 'delivered',
          },
          201,
        );
      }
      if (url.pathname === '/api/v1/conversations/conv_top_1/attachments' && input.method === 'POST') {
        return jsonResponse(
          {
            id: 'att_2',
            sha256: '0'.repeat(64),
            filename: 'notes.txt',
            mime_type: 'text/plain',
            size_bytes: 128,
            role: 'input',
          },
          201,
        );
      }
      if (url.pathname === '/api/v1/attachments/att_1/content' && input.method === 'GET') {
        return new Response('file-bytes', { status: 200 });
      }
      if (url.pathname === '/api/v1/boards/brd_ops/topics/top_task/moderate' && input.method === 'POST') {
        pinned = true;
        return jsonResponse({
          id: 'top_task',
          board_id: 'brd_ops',
          kind: 'task',
          title: 'Investigate latency',
          state: topicState,
          pinned: true,
          version: 3,
        });
      }
      if (url.pathname === '/api/v1/boards/brd_ops/posts/post_1/moderate' && input.method === 'POST') {
        return jsonResponse({
          id: 'post_1',
          topic_id: 'top_task',
          board_id: 'brd_ops',
          author_kind: 'bot',
          author_id: 'scout',
          body: 'Found spike on EU shard',
          hidden: true,
          delivery: 'hidden',
        });
      }
      if (url.pathname === '/api/v1/addresses') {
        return jsonResponse({ items: [{ address: '@scout', kind: 'bot', id: 'scout' }] });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(<BoardTopicScreen boardId="brd_ops" topicId="top_task" />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'board', act: 'read' },
        { obj: 'board', act: 'write' },
        { obj: 'board', act: 'admin' },
      ],
    });

    expect(await screen.findByTestId('board-topic-state-pill')).toHaveTextContent('Ready');
    expect(screen.getByText('Untrusted')).toBeInTheDocument();

    // Claim for scout -> state label becomes "Claimed"
    await user.click(screen.getByTestId('board-topic-state'));
    await waitFor(() => {
      expect(screen.getByTestId('board-topic-state-pill')).toHaveTextContent('Claimed');
    });

    // Refused state move shows 409 error text
    await user.selectOptions(screen.getByLabelText('Task state'), 'done');
    await user.click(screen.getByTestId('board-topic-state'));
    expect(await screen.findByTestId('board-topic-error')).toHaveTextContent('board_bad_move');

    // Pin, moderate post, download attachment, reply, attach, send
    await user.click(screen.getByTestId('board-topic-pin'));
    await user.click(screen.getByTestId('board-post-moderate'));
    await user.click(screen.getByTestId('board-attachment-open'));
    await user.click(screen.getByTestId('board-post-reply'));
    await user.click(screen.getByTestId('board-post-attach'));
    await user.type(screen.getByTestId('board-post-compose'), 'Thanks @scout');
    await user.click(screen.getByTestId('board-post-send'));
  });

  it('supports board-topic-accept on question topics and offline/error states', async () => {
    const user = userEvent.setup();
    let accepted = false;
    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname.endsWith('/topics/top_q') && input.method === 'GET') {
        return jsonResponse({
          id: 'top_q',
          board_id: 'brd_ops',
          kind: 'question',
          title: 'How to reset cache?',
          state: accepted ? 'answered' : 'open',
          accepted_post_id: accepted ? 'p_ans' : undefined,
          version: 1,
        });
      }
      if (url.pathname.endsWith('/topics/top_q') && input.method === 'PATCH') {
        accepted = true;
        return jsonResponse({
          id: 'top_q',
          board_id: 'brd_ops',
          kind: 'question',
          title: 'How to reset cache?',
          state: 'answered',
          accepted_post_id: 'p_ans',
          version: 2,
        });
      }
      if (url.pathname.endsWith('/posts')) {
        return jsonResponse({
          items: [
            {
              id: 'p_ans',
              topic_id: 'top_q',
              board_id: 'brd_ops',
              author_kind: 'user',
              author_id: 'u2',
              body: 'Run make clean',
              delivery: 'delivered',
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/addresses') return jsonResponse({ items: [] });
      return jsonResponse({}, 404);
    });

    const { unmount } = renderWithProviders(
      <BoardTopicScreen boardId="brd_ops" topicId="top_q" />,
      {
        fetchImpl: fetchMock as unknown as typeof fetch,
        permissions: [
          { obj: 'board', act: 'read' },
          { obj: 'board', act: 'write' },
        ],
      },
    );

    await user.click(await screen.findByTestId('board-topic-accept'));
    await waitFor(() => {
      expect(screen.getByTestId('board-topic-state-pill')).toHaveTextContent('Answered');
    });
    unmount();

    // Offline state
    Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
    renderWithProviders(<BoardsScreen />, {
      fetchImpl: vi.fn(async () => jsonResponse({ items: [] })) as unknown as typeof fetch,
      permissions: [{ obj: 'board', act: 'read' }],
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });
});
