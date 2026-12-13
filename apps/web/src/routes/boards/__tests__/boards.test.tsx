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
import {
  ACCOUNT_ACME_ID,
  ATTACHMENT_PRIMARY_ID,
  BOARD_ACCOUNT_ALL_ID,
  BOARD_COMMUNITY_ID,
  BOT_ATLAS_ID,
  BOT_SCOUT_ID,
  CONVERSATION_TOPIC_ID,
  POST_PRIMARY_ID,
  TOPIC_PRIMARY_ID,
  USER_OWNER_ID,
} from '../../../test/collabIds';
import { OBJECT_URL_REVOKE_DELAY_MS } from '../../../lib/blobs';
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
      user: {
        id: USER_OWNER_ID,
        email: 'owner@acme.test',
        name: 'Owner',
        accountId: ACCOUNT_ACME_ID,
      },
      permissions: new Set(opts.permissions.map((p) => `${p.obj}:${p.act}`)),
      permissionsLoaded: true,
    },
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return {
    ...render(
      <QueryClientProvider client={queryClient}>
        <ApiClientProvider bundle={bundle}>
          <AuthProvider controller={auth}>{ui}</AuthProvider>
        </ApiClientProvider>
      </QueryClientProvider>,
    ),
    queryClient,
    bundle,
    auth,
  };
}

const SAMPLE_BOARDS = [
  {
    id: BOARD_ACCOUNT_ALL_ID,
    slug: 'account-all',
    name: 'Account Announcements',
    tier: 'account_all',
    visibility: 'account',
    posting: 'members',
    bot_access: 'read_post',
    moderation: 'none',
    version: 1,
  },
  {
    id: BOARD_COMMUNITY_ID,
    slug: 'ops',
    name: 'Ops Community',
    tier: 'community',
    visibility: 'account',
    posting: 'members',
    bot_access: 'read_post',
    moderation: 'none',
    version: 3,
  },
];

const SAMPLE_BOTS = [
  { id: BOT_ATLAS_ID, name: 'Atlas', handle: 'atlas', address: '@atlas' },
  { id: BOT_SCOUT_ID, name: 'Scout', handle: 'scout', address: '@scout' },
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
      if (url.pathname === '/api/v1/bots') return jsonResponse({ items: SAMPLE_BOTS });
      if (url.pathname === '/api/v1/boards' && input.method === 'GET') {
        return jsonResponse({ items: SAMPLE_BOARDS });
      }
      if (url.pathname.endsWith('/topics') && input.method === 'GET') {
        return jsonResponse({
          items: topicCreated
            ? [
                {
                  id: TOPIC_PRIMARY_ID,
                  board_id: BOARD_ACCOUNT_ALL_ID,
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
            id: TOPIC_PRIMARY_ID,
            board_id: BOARD_ACCOUNT_ALL_ID,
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

    await user.click(screen.getByTestId('board-empty-topic-new'));
    await user.type(screen.getByLabelText('Topic title'), 'Kickoff');
    await user.type(screen.getByLabelText('Topic body'), 'Hello board!');
    await user.click(screen.getByTestId('board-topic-submit'));

    expect(await screen.findByTestId('board-topic-row')).toHaveTextContent('Kickoff');
  });

  it('AC5 (B12, B13, A10, X11): Exercises all S47 clickables, user ULID + bot picker join, visibility select, settings with expected_version + 409 conflict, and initialBoardId sync', async () => {
    const user = userEvent.setup();
    const openedTopics: Array<[string, string]> = [];
    const joinPayloads: Array<Record<string, unknown>> = [];
    const createPayloads: Array<Record<string, unknown>> = [];
    const patchPayloads: Array<Record<string, unknown>> = [];
    let patchAttempts = 0;

    const members = [
      {
        board_id: BOARD_COMMUNITY_ID,
        member_kind: 'bot',
        member_id: BOT_ATLAS_ID,
        mode: 'subscribed',
        notify: 'mentions',
      },
    ];

    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots' && input.method === 'GET') {
        return jsonResponse({ items: SAMPLE_BOTS });
      }
      if (url.pathname === '/api/v1/boards' && input.method === 'GET') {
        return jsonResponse({ items: SAMPLE_BOARDS });
      }
      if (url.pathname === '/api/v1/boards' && input.method === 'POST') {
        createPayloads.push((await input.json()) as Record<string, unknown>);
        return jsonResponse(
          { id: '01J0SEED000000000000BRD099', slug: 'sec', name: 'Security', tier: 'community', visibility: 'org' },
          201,
        );
      }
      if (url.pathname === `/api/v1/boards/${BOARD_COMMUNITY_ID}` && input.method === 'PATCH') {
        patchAttempts += 1;
        patchPayloads.push((await input.json()) as Record<string, unknown>);
        if (patchAttempts === 1) {
          return jsonResponse({ detail: 'Stale board version' }, 409);
        }
        return jsonResponse({ ...SAMPLE_BOARDS[1], moderation: 'pre', version: 4 });
      }
      if (url.pathname.endsWith('/topics') && input.method === 'GET') {
        return jsonResponse({
          items: [
            {
              id: TOPIC_PRIMARY_ID,
              board_id: BOARD_COMMUNITY_ID,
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
        const body = (await input.json()) as Record<string, unknown>;
        joinPayloads.push(body);
        return jsonResponse({ board_id: BOARD_COMMUNITY_ID, ...body }, 201);
      }
      if (url.pathname.endsWith('/subscription') && input.method === 'PUT') {
        return jsonResponse({ ...members[0], mode: 'digest' });
      }
      if (url.pathname.includes('/members/') && input.method === 'DELETE') {
        return new Response(null, { status: 204 });
      }
      return jsonResponse({}, 404);
    });

    const { rerender, queryClient, bundle, auth } = renderWithProviders(
      <BoardsScreen
        initialBoardId={BOARD_ACCOUNT_ALL_ID}
        onNavigateTopic={(b, t) => openedTopics.push([b, t])}
      />,
      {
        fetchImpl: fetchMock as unknown as typeof fetch,
        permissions: [
          { obj: 'bot', act: 'read' },
          { obj: 'board', act: 'read' },
          { obj: 'board', act: 'write' },
          { obj: 'board', act: 'admin' },
        ],
      },
    );

    const rows = await screen.findAllByTestId('board-row');
    expect(rows[0]).toHaveAttribute('aria-current', 'true');

    // B13: Updating initialBoardId prop syncs selected board
    rerender(
      <QueryClientProvider client={queryClient}>
        <ApiClientProvider bundle={bundle}>
          <AuthProvider controller={auth}>
            <BoardsScreen
              initialBoardId={BOARD_COMMUNITY_ID}
              onNavigateTopic={(b, t) => openedTopics.push([b, t])}
            />
          </AuthProvider>
        </ApiClientProvider>
      </QueryClientProvider>,
    );
    await waitFor(() => {
      expect(screen.getAllByTestId('board-row')[1]).toHaveAttribute('aria-current', 'true');
    });

    await user.click(screen.getByTestId('board-discover-toggle'));

    // A10: Create board defaults visibility to account and honors selection
    await user.click(screen.getByTestId('board-create'));
    const visSelect = screen.getByTestId('board-create-visibility') as HTMLSelectElement;
    expect(visSelect.value).toBe('account');
    await user.selectOptions(visSelect, 'invite');
    await user.type(screen.getByLabelText('Board name'), 'Security');
    await user.click(screen.getByTestId('board-create-submit'));
    expect(createPayloads[0]).toMatchObject({ name: 'Security', visibility: 'invite' });

    // X11: Re-select Ops Community board, save settings -> expected_version + 409 conflict + retry
    await user.click(screen.getAllByTestId('board-row')[1]!);
    await user.click(screen.getByRole('button', { name: 'Settings' }));
    await user.selectOptions(screen.getByTestId('board-settings-moderation'), 'pre');
    await user.click(screen.getByTestId('board-settings-save'));
    expect(await screen.findByRole('alert')).toHaveTextContent('Stale board version');
    expect(patchPayloads[0]).toMatchObject({ expected_version: 3, moderation: 'pre' });

    await user.click(screen.getByTestId('board-settings-save'));
    await waitFor(() => {
      expect(patchPayloads).toHaveLength(2);
    });

    // Filter topics and click topic row
    await user.selectOptions(screen.getByLabelText('Filter by topic kind'), 'task');
    const topicRow = await screen.findByTestId('board-topic-row');
    await user.click(topicRow);
    expect(openedTopics).toEqual([[BOARD_COMMUNITY_ID, TOPIC_PRIMARY_ID]]);

    // B12: Join as signed-in user ULID (never email) and join as bot picker ULID
    await user.click(screen.getByTestId('board-join'));
    expect(joinPayloads[0]).toMatchObject({ member_kind: 'user', member_id: USER_OWNER_ID });

    await user.selectOptions(screen.getByLabelText('Member kind'), 'bot');
    await user.selectOptions(screen.getByTestId('board-join-bot-select'), BOT_SCOUT_ID);
    await user.click(screen.getByTestId('board-join'));
    expect(joinPayloads[1]).toMatchObject({ member_kind: 'bot', member_id: BOT_SCOUT_ID });

    const subSelect = await screen.findByTestId('board-member-subscription');
    await user.selectOptions(subSelect, 'digest');
    await user.click(screen.getByTestId('board-leave'));
    await user.click(await screen.findByTestId('board-leave-confirm'));
  });

  it('AC3 (B6, B7, B10, B11, A8): Task claim, 409 error, pending_moderation approve, 3-step real SHA-256 blob upload, per-attachment download testid, and posts error retry', async () => {
    const user = userEvent.setup();
    let topicState = 'ready';
    let pinned = false;
    let postsErrorOnce = true;
    const moderateActions: string[] = [];
    const blobRequests: Array<{ url: string; method: string; body?: unknown }> = [];

    const createObjectUrlSpy = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:mock-download');
    const revokeObjectUrlSpy = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined);

    const fetchMock = vi.fn(async (input: Request | string | URL, init?: RequestInit) => {
      const reqUrl = typeof input === 'string' || input instanceof URL ? String(input) : input.url;
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const url = new URL(reqUrl, 'http://localhost');

      if (url.href === 'https://blobs.local/presigned-upload' && method === 'PUT') {
        blobRequests.push({ url: url.href, method });
        return new Response(null, { status: 200 });
      }
      if (url.pathname === `/api/v1/boards/${BOARD_COMMUNITY_ID}/topics/${TOPIC_PRIMARY_ID}` && method === 'GET') {
        return jsonResponse({
          id: TOPIC_PRIMARY_ID,
          board_id: BOARD_COMMUNITY_ID,
          conversation_id: CONVERSATION_TOPIC_ID,
          kind: 'task',
          title: 'Investigate latency',
          state: topicState,
          pinned,
          version: 1,
        });
      }
      if (url.pathname === `/api/v1/boards/${BOARD_COMMUNITY_ID}/topics/${TOPIC_PRIMARY_ID}` && method === 'PATCH') {
        const body = (await (input as Request).json()) as { state?: string };
        if (body.state === 'done') {
          return jsonResponse({ detail: 'Cannot jump directly to done (board_bad_move)', status: 409 }, 409);
        }
        topicState = body.state ?? 'working';
        return jsonResponse({
          id: TOPIC_PRIMARY_ID,
          board_id: BOARD_COMMUNITY_ID,
          conversation_id: CONVERSATION_TOPIC_ID,
          kind: 'task',
          title: 'Investigate latency',
          state: topicState,
          pinned,
          version: 2,
        });
      }
      if (url.pathname === `/api/v1/boards/${BOARD_COMMUNITY_ID}/topics/${TOPIC_PRIMARY_ID}/posts` && method === 'GET') {
        if (postsErrorOnce) {
          postsErrorOnce = false;
          return jsonResponse({ detail: 'Posts service unavailable' }, 503);
        }
        return jsonResponse({
          items: [
            {
              id: POST_PRIMARY_ID,
              topic_id: TOPIC_PRIMARY_ID,
              board_id: BOARD_COMMUNITY_ID,
              author_kind: 'bot',
              author_id: BOT_SCOUT_ID,
              author_address: '@scout',
              body: 'Found spike on EU shard',
              tainted: true,
              delivery: 'pending_moderation',
              attachments: [
                {
                  id: ATTACHMENT_PRIMARY_ID,
                  sha256: 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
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
      if (url.pathname === `/api/v1/boards/${BOARD_COMMUNITY_ID}/topics/${TOPIC_PRIMARY_ID}/posts` && method === 'POST') {
        return jsonResponse(
          {
            id: '01J0SEED000000000000PST002',
            topic_id: TOPIC_PRIMARY_ID,
            board_id: BOARD_COMMUNITY_ID,
            author_kind: 'user',
            author_id: USER_OWNER_ID,
            body: 'Thanks @scout',
            delivery: 'delivered',
          },
          201,
        );
      }
      if (url.pathname === '/api/v1/blobs/uploads' && method === 'POST') {
        const body = (await (input as Request).json()) as {
          sha256: string;
          finalize?: boolean;
        };
        blobRequests.push({ url: url.pathname, method, body });
        if (!body.finalize) {
          return jsonResponse(
            {
              exists: false,
              upload_url: 'https://blobs.local/presigned-upload',
              upload_method: 'PUT',
              upload_headers: { 'Content-Type': 'text/plain' },
            },
            200,
          );
        }
        return jsonResponse({ exists: true, sha256: body.sha256 }, 200);
      }
      if (url.pathname === `/api/v1/conversations/${CONVERSATION_TOPIC_ID}/attachments` && method === 'POST') {
        const body = (await (input as Request).json()) as { sha256: string; filename: string };
        blobRequests.push({ url: url.pathname, method, body });
        return jsonResponse(
          {
            id: '01J0SEED000000000000ATT002',
            sha256: body.sha256,
            filename: body.filename,
            mime_type: 'text/plain',
            size_bytes: 11,
            role: 'input',
          },
          201,
        );
      }
      if (url.pathname === `/api/v1/attachments/${ATTACHMENT_PRIMARY_ID}/content` && method === 'GET') {
        return new Response('file-bytes', { status: 200, headers: { 'Content-Type': 'text/plain' } });
      }
      if (url.pathname === `/api/v1/boards/${BOARD_COMMUNITY_ID}/topics/${TOPIC_PRIMARY_ID}/moderate` && method === 'POST') {
        pinned = true;
        return jsonResponse({
          id: TOPIC_PRIMARY_ID,
          board_id: BOARD_COMMUNITY_ID,
          conversation_id: CONVERSATION_TOPIC_ID,
          kind: 'task',
          title: 'Investigate latency',
          state: topicState,
          pinned: true,
          version: 3,
        });
      }
      if (url.pathname === `/api/v1/boards/${BOARD_COMMUNITY_ID}/posts/${POST_PRIMARY_ID}/moderate` && method === 'POST') {
        const body = (await (input as Request).json()) as { action: string };
        moderateActions.push(body.action);
        return jsonResponse({
          id: POST_PRIMARY_ID,
          topic_id: TOPIC_PRIMARY_ID,
          board_id: BOARD_COMMUNITY_ID,
          author_kind: 'bot',
          author_id: BOT_SCOUT_ID,
          body: 'Found spike on EU shard',
          delivery: body.action === 'approve' ? 'delivered' : 'hidden',
        });
      }
      if (url.pathname === '/api/v1/addresses') {
        return jsonResponse({ items: [{ address: '@scout', kind: 'bot', id: BOT_SCOUT_ID }] });
      }
      return jsonResponse({}, 404);
    });

    vi.stubGlobal('fetch', fetchMock);

    renderWithProviders(
      <BoardTopicScreen boardId={BOARD_COMMUNITY_ID} topicId={TOPIC_PRIMARY_ID} />,
      {
        fetchImpl: fetchMock as unknown as typeof fetch,
        permissions: [
          { obj: 'board', act: 'read' },
          { obj: 'board', act: 'write' },
          { obj: 'board', act: 'admin' },
          { obj: 'attachment', act: 'read' },
          { obj: 'attachment', act: 'write' },
          { obj: 'blob', act: 'write' },
        ],
      },
    );

    // B11: posts error state renders retry button and loads posts on click
    const retryBtn = await screen.findByRole('button', { name: 'Retry' });
    await user.click(retryBtn);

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

    // B10: Approve pending_moderation post sends { action: 'approve' }
    await user.click(screen.getByTestId('board-post-approve'));
    expect(moderateActions).toContain('approve');

    // Pin, hide post, per-attachment download (A8/B7), reply
    await user.click(screen.getByTestId('board-topic-pin'));
    await user.click(screen.getByTestId('board-post-moderate'));
    await user.click(screen.getByTestId(`board-attachment-open-${ATTACHMENT_PRIMARY_ID}`));
    await waitFor(() => {
      expect(createObjectUrlSpy).toHaveBeenCalledTimes(1);
    });
    expect(revokeObjectUrlSpy).not.toHaveBeenCalled();
    await waitFor(
      () => {
        expect(revokeObjectUrlSpy).toHaveBeenCalledWith('blob:mock-download');
      },
      { timeout: OBJECT_URL_REVOKE_DELAY_MS + 1_000 },
    );

    await user.click(screen.getByTestId('board-post-reply'));

    // B6: Real 3-step blob upload (SHA-256 + presigned PUT + finalize + attach to conversation_id)
    const file = new File(['hello world'], 'notes.txt', { type: 'text/plain' });
    await user.upload(screen.getByTestId('board-post-attach-file'), file);
    await user.click(screen.getByTestId('board-post-attach'));
    await waitFor(() => {
      expect(blobRequests.some((r) => r.url === 'https://blobs.local/presigned-upload')).toBe(true);
    });
    expect(
      blobRequests.some(
        (r) =>
          r.url === `/api/v1/conversations/${CONVERSATION_TOPIC_ID}/attachments` &&
          (r.body as { sha256?: string })?.sha256 ===
            'b94d27b9934d3e08a52e52d7da7dabfac484efe37a5380ee9088f7ace2efcde9',
      ),
    ).toBe(true);

    await user.type(screen.getByTestId('board-post-compose'), 'Thanks @scout');
    await user.click(screen.getByTestId('board-post-send'));
  });

  it('supports board-topic-accept on question topics, disables attach when conversation_id is null, and handles offline state', async () => {
    const user = userEvent.setup();
    let accepted = false;
    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname.endsWith(`/topics/${TOPIC_PRIMARY_ID}`) && input.method === 'GET') {
        return jsonResponse({
          id: TOPIC_PRIMARY_ID,
          board_id: BOARD_COMMUNITY_ID,
          kind: 'question',
          title: 'How to reset cache?',
          state: accepted ? 'answered' : 'open',
          accepted_post_id: accepted ? POST_PRIMARY_ID : undefined,
          version: 1,
        });
      }
      if (url.pathname.endsWith(`/topics/${TOPIC_PRIMARY_ID}`) && input.method === 'PATCH') {
        accepted = true;
        return jsonResponse({
          id: TOPIC_PRIMARY_ID,
          board_id: BOARD_COMMUNITY_ID,
          kind: 'question',
          title: 'How to reset cache?',
          state: 'answered',
          accepted_post_id: POST_PRIMARY_ID,
          version: 2,
        });
      }
      if (url.pathname.endsWith('/posts')) {
        return jsonResponse({
          items: [
            {
              id: POST_PRIMARY_ID,
              topic_id: TOPIC_PRIMARY_ID,
              board_id: BOARD_COMMUNITY_ID,
              author_kind: 'user',
              author_id: USER_OWNER_ID,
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
      <BoardTopicScreen boardId={BOARD_COMMUNITY_ID} topicId={TOPIC_PRIMARY_ID} />,
      {
        fetchImpl: fetchMock as unknown as typeof fetch,
        permissions: [
          { obj: 'board', act: 'read' },
          { obj: 'board', act: 'write' },
          { obj: 'attachment', act: 'write' },
          { obj: 'blob', act: 'write' },
        ],
      },
    );

    await user.click(await screen.findByTestId('board-topic-accept'));
    await waitFor(() => {
      expect(screen.getByTestId('board-topic-state-pill')).toHaveTextContent('Answered');
    });
    // Missing conversation_id keeps attach button disabled
    expect(screen.getByTestId('board-post-attach')).toBeDisabled();
    unmount();

    Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
    const { unmount: unmountOffline } = renderWithProviders(<BoardsScreen />, {
      fetchImpl: vi.fn(async () => jsonResponse({ items: [] })) as unknown as typeof fetch,
      permissions: [{ obj: 'board', act: 'read' }],
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
    unmountOffline();
  });

  it('AC (R2-8 & 202): Member ID input can be cleared (disabling board-join), re-enabled on valid ULID, and shows pending approval message on HTTP 202', async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/boards' && input.method === 'GET') {
        return jsonResponse({
          items: [
            {
              id: BOARD_COMMUNITY_ID,
              slug: 'go-agents',
              name: 'Go Agents',
              tier: 'community',
              visibility: 'public',
              version: 1,
            },
          ],
        });
      }
      if (url.pathname === `/api/v1/boards/${BOARD_COMMUNITY_ID}/topics`) {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === `/api/v1/boards/${BOARD_COMMUNITY_ID}/members` && input.method === 'GET') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === `/api/v1/boards/${BOARD_COMMUNITY_ID}/members` && input.method === 'POST') {
        return jsonResponse(
          {
            status: 'pending_approval',
            board_id: BOARD_COMMUNITY_ID,
            member_kind: 'user',
            member_id: USER_OWNER_ID,
            peer_request_id: '01J0SEED000000000000PRQ001',
          },
          202,
        );
      }
      if (url.pathname === '/api/v1/bots') return jsonResponse({ items: [] });
      return jsonResponse({}, 404);
    });

    renderWithProviders(<BoardsScreen />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'board', act: 'read' },
        { obj: 'board', act: 'write' },
        { obj: 'bot', act: 'read' },
      ],
    });

    const memberInput = (await screen.findByLabelText('Member ID')) as HTMLInputElement;
    expect(memberInput.value).toBe(USER_OWNER_ID);
    await user.clear(memberInput);
    expect(memberInput.value).toBe('');
    expect(screen.getByTestId('board-join')).toBeDisabled();

    await user.type(memberInput, USER_OWNER_ID);
    expect(screen.getByTestId('board-join')).toBeEnabled();
    await user.click(screen.getByTestId('board-join'));
    expect(await screen.findByText('Join request sent for approval.')).toBeInTheDocument();
  });
});
