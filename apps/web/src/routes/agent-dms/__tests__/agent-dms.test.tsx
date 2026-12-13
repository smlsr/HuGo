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
  BOT_ATLAS_ID,
  BOT_SCOUT_ID,
  DM_PRIMARY_ID,
  PEER_REQUEST_PRIMARY_ID,
  USER_OWNER_ID,
} from '../../../test/collabIds';
import {
  AgentDmsScreen,
  ApprovalsInboxWithPeers,
  BotIdentityPanel,
} from '../index';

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
  const wrapper = ({ children }: { children: React.ReactNode }) => (
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider bundle={bundle}>
        <AuthProvider controller={auth}>{children}</AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>
  );
  return { ...render(ui, { wrapper }), queryClient };
}

const BOT_ATLAS = {
  id: BOT_ATLAS_ID,
  name: 'Atlas',
  handle: 'atlas',
  address: '@atlas',
  peer_card: 'Ops bot',
  timezone: '',
};

const BOT_SCOUT = {
  id: BOT_SCOUT_ID,
  name: 'Scout',
  handle: 'scout',
  address: '@scout',
};

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
});

describe('CAP-COLLAB-UI-02 Agent DMs (S49), Bot Identity Panel (S05), and Peer Approvals (S10)', () => {
  it('AC1 (B1, B2): Viewer without approval:answer cannot see peer request decision buttons; without bot:write/admin cannot see peer-mode-select', async () => {
    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}`) {
        return jsonResponse(BOT_ATLAS);
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/dms`) {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/peer-policy`) {
        return jsonResponse({
          bot_id: BOT_ATLAS_ID,
          inbound_mode: 'approve_requests',
          max_inbound_per_hour: 20,
          grants: [],
        });
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/peer-requests`) {
        return jsonResponse({
          items: [
            {
              id: PEER_REQUEST_PRIMARY_ID,
              from_address: '@scout',
              to_address: '@atlas',
              to_bot_id: BOT_ATLAS_ID,
              channel: 'dm',
              preview: 'Need Q4 numbers',
              status: 'pending',
            },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(<AgentDmsScreen botId={BOT_ATLAS_ID} />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'dm', act: 'read' },
        { obj: 'bot', act: 'read' },
        { obj: 'bot', act: 'write' },
      ],
    });

    expect(await screen.findByTestId('peer-mode-pill')).toHaveTextContent('Approve requests');
    // B2: bot:write shows peer-mode-select, but B1: without approval:answer decision buttons stay hidden
    expect(screen.getByTestId('peer-mode-select')).toBeInTheDocument();
    expect(screen.queryByTestId('peer-request-allow-once')).not.toBeInTheDocument();
    expect(screen.queryByTestId('dm-new')).not.toBeInTheDocument();
  });

  it('AC2 (B3, B9, X13): Resolves bot @address for from_address & outgoing detection, handles Allow once with approval:answer, and supports per-section retry', async () => {
    const user = userEvent.setup();
    let approved = false;
    let inboundMode = 'approve_requests';
    let dmsFailOnce = true;
    const openDmPayloads: Array<Record<string, unknown>> = [];
    const grants = [
      { id: 'gr_1', bot_id: BOT_ATLAS_ID, peer_address: '@ops', scope: 'dm', status: 'approved' },
    ];

    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}` && input.method === 'GET') {
        return jsonResponse(BOT_ATLAS);
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/dms` && input.method === 'GET') {
        if (dmsFailOnce) {
          dmsFailOnce = false;
          return jsonResponse({ detail: 'DM store unavailable' }, 503);
        }
        return jsonResponse({
          items: [
            {
              id: DM_PRIMARY_ID,
              initiator: { address: '@atlas', bot_id: BOT_ATLAS_ID },
              recipient: { address: '@scout', bot_id: BOT_SCOUT_ID },
              status: 'open',
              hop: 1,
            },
          ],
        });
      }
      if (url.pathname === `/api/v1/dms/${DM_PRIMARY_ID}/messages` && input.method === 'GET') {
        return jsonResponse({
          items: approved
            ? [
                {
                  id: 'msg_1',
                  dm_id: DM_PRIMARY_ID,
                  from_address: '@scout',
                  intent: 'question',
                  text: 'Held question now delivered!',
                  delivery: 'delivered',
                  tainted: true,
                },
              ]
            : [],
        });
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/peer-policy` && input.method === 'GET') {
        return jsonResponse({
          bot_id: BOT_ATLAS_ID,
          inbound_mode: inboundMode,
          max_inbound_per_hour: 20,
          grants,
          version: 1,
        });
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/peer-policy` && input.method === 'PUT') {
        const body = (await input.json()) as { inbound_mode: string; max_inbound_per_hour?: number };
        inboundMode = body.inbound_mode;
        return jsonResponse({
          bot_id: BOT_ATLAS_ID,
          inbound_mode: inboundMode,
          max_inbound_per_hour: body.max_inbound_per_hour ?? 20,
          grants,
          version: 2,
        });
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/peer-requests` && input.method === 'GET') {
        return jsonResponse({
          items: approved
            ? []
            : [
                {
                  id: PEER_REQUEST_PRIMARY_ID,
                  dm_id: DM_PRIMARY_ID,
                  from_address: '@scout',
                  to_address: '@atlas',
                  to_bot_id: BOT_ATLAS_ID,
                  channel: 'dm',
                  preview: 'Held question now delivered!',
                  status: 'pending',
                },
              ],
        });
      }
      if (url.pathname === `/api/v1/peer-requests/${PEER_REQUEST_PRIMARY_ID}/decision` && input.method === 'POST') {
        approved = true;
        return jsonResponse({
          id: PEER_REQUEST_PRIMARY_ID,
          dm_id: DM_PRIMARY_ID,
          from_address: '@scout',
          to_bot_id: BOT_ATLAS_ID,
          channel: 'dm',
          status: 'approved',
          decision: 'allow_once',
        });
      }
      if (url.pathname === '/api/v1/addresses/resolve') {
        return jsonResponse({ address: '@scout', kind: 'bot', id: BOT_SCOUT_ID });
      }
      if (url.pathname === '/api/v1/dms' && input.method === 'POST') {
        const body = (await input.json()) as Record<string, unknown>;
        openDmPayloads.push(body);
        return jsonResponse(
          {
            dm: {
              id: '01J0SEED000000000000DMC002',
              initiator: { address: '@atlas', bot_id: BOT_ATLAS_ID },
              recipient: { address: '@scout', bot_id: BOT_SCOUT_ID },
              status: 'pending_approval',
            },
            delivery: 'pending_approval',
          },
          201,
        );
      }
      if (url.pathname === `/api/v1/dms/${DM_PRIMARY_ID}/messages` && input.method === 'POST') {
        return jsonResponse(
          {
            id: 'msg_2',
            dm_id: DM_PRIMARY_ID,
            from_address: 'owner@acme.test',
            intent: 'result',
            text: 'Go ahead',
            delivery: 'delivered',
          },
          201,
        );
      }
      if (url.pathname === `/api/v1/dms/${DM_PRIMARY_ID}/close` && input.method === 'POST') {
        return jsonResponse({
          id: DM_PRIMARY_ID,
          initiator: { address: '@atlas', bot_id: BOT_ATLAS_ID },
          recipient: { address: '@scout', bot_id: BOT_SCOUT_ID },
          status: 'closed',
        });
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/peer-grants/gr_1` && input.method === 'DELETE') {
        grants.length = 0;
        return new Response(null, { status: 204 });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(<AgentDmsScreen botId={BOT_ATLAS_ID} />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'dm', act: 'read' },
        { obj: 'dm', act: 'write' },
        { obj: 'bot', act: 'read' },
        { obj: 'bot', act: 'write' },
        { obj: 'bot', act: 'admin' },
        { obj: 'approval', act: 'answer' },
      ],
    });

    // B9: DM list error state surfaces Retry button
    const retryBtn = await screen.findByRole('button', { name: 'Retry' });
    await user.click(retryBtn);

    // B3/X13: Header & outgoing DM row use resolved @atlas (never @<ULID>)
    expect(await screen.findByTestId('dm-row')).toHaveTextContent('Messaged @scout');
    expect(screen.getByTestId('screen-agent-dms')).not.toHaveTextContent(`@${BOT_ATLAS_ID}`);

    // Click Allow once -> request clears & held message appears in DM
    await user.click(await screen.findByTestId('peer-request-allow-once'));
    await waitFor(() => {
      expect(screen.queryByTestId('peer-request-card')).not.toBeInTheDocument();
    });
    expect(await screen.findByText('Held question now delivered!')).toBeInTheDocument();

    // B3: Open new DM uses resolved from_address: '@atlas' (never '@<ULID>')
    await user.click(screen.getByTestId('dm-new'));
    await user.type(screen.getByLabelText('To address'), '@scout');
    await user.type(screen.getByLabelText('DM message text'), 'Ping');
    await user.click(screen.getByTestId('dm-new-submit'));
    expect(await screen.findByTestId('dm-delivery-status')).toHaveTextContent('Waiting for approval');
    expect(openDmPayloads[0]).toMatchObject({ from_address: '@atlas', to_address: '@scout' });

    // Select DM row, send reply, close DM
    await user.click(screen.getByTestId('dm-row'));
    await user.type(screen.getByLabelText('Reply in DM'), 'Go ahead');
    await user.click(screen.getByTestId('dm-send'));
    await user.click(screen.getByTestId('dm-close'));
    await user.click(await screen.findByTestId('dm-close-confirm'));

    // Change peer mode & revoke standing grant
    await user.selectOptions(screen.getByTestId('peer-mode-select'), 'allow_all');
    expect(await screen.findByTestId('peer-mode-pill')).toHaveTextContent('Allow all');
    await user.click(screen.getByTestId('peer-grant-revoke'));
    await user.click(await screen.findByTestId('peer-grant-revoke-confirm'));
  });

  it('AC3 (B4, B5): S05 BotIdentityPanel seeds from GET /bots/{id} with empty timezone placeholder; S10 ApprovalsInboxWithPeers fans out across all bots with approval:answer', async () => {
    const user = userEvent.setup();
    const peerNav: string[] = [];
    const peerRequestFetches: string[] = [];

    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots' && input.method === 'GET') {
        return jsonResponse({ items: [BOT_ATLAS, BOT_SCOUT] });
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}` && input.method === 'GET') {
        return jsonResponse(BOT_ATLAS);
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/peer-policy`) {
        return jsonResponse({ bot_id: BOT_ATLAS_ID, inbound_mode: 'approve_requests' });
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/identity` && input.method === 'PUT') {
        return jsonResponse({ bot_id: BOT_ATLAS_ID, handle: 'atlas-ops', address: '@atlas-ops' });
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/owner` && input.method === 'PUT') {
        return jsonResponse({ bot_id: BOT_ATLAS_ID, handle: 'atlas-ops', owner_user_id: USER_OWNER_ID });
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/tasks`) {
        return jsonResponse({
          items: [
            {
              bot_id: BOT_ATLAS_ID,
              task_slug: 'weekly',
              task_name: 'Weekly Report',
              address: '@atlas/weekly',
              kind: 'routine',
              status: 'active',
            },
          ],
        });
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/peer-requests`) {
        peerRequestFetches.push(BOT_ATLAS_ID);
        return jsonResponse({
          items: [
            {
              id: PEER_REQUEST_PRIMARY_ID,
              from_address: '@scout',
              to_address: '@atlas',
              to_bot_id: BOT_ATLAS_ID,
              channel: 'dm',
              preview: 'Can I hand off this ticket?',
              status: 'pending',
            },
          ],
        });
      }
      if (url.pathname === `/api/v1/bots/${BOT_SCOUT_ID}/peer-requests`) {
        peerRequestFetches.push(BOT_SCOUT_ID);
        return jsonResponse({ items: [] });
      }
      if (url.pathname === `/api/v1/peer-requests/${PEER_REQUEST_PRIMARY_ID}/decision`) {
        return jsonResponse({
          id: PEER_REQUEST_PRIMARY_ID,
          from_address: '@scout',
          to_bot_id: BOT_ATLAS_ID,
          channel: 'dm',
          status: 'approved',
          decision: 'always_allow',
        });
      }
      return jsonResponse({}, 404);
    });

    const { unmount } = renderWithProviders(
      <BotIdentityPanel botId={BOT_ATLAS_ID} onNavigatePeer={(b) => peerNav.push(b)} />,
      {
        fetchImpl: fetchMock as unknown as typeof fetch,
        permissions: [
          { obj: 'bot', act: 'read' },
          { obj: 'bot', act: 'write' },
          { obj: 'bot', act: 'admin' },
        ],
      },
    );

    // B4: Handle seeded from GET /bots/{id}; unset timezone stays empty with IANA placeholder
    await waitFor(() => {
      expect((screen.getByLabelText('Bot handle') as HTMLInputElement).value).toBe('atlas');
    });
    const tzInput = screen.getByLabelText('Bot timezone') as HTMLInputElement;
    expect(tzInput.value).toBe('');
    expect(tzInput.placeholder).toContain('IANA');

    await user.click(screen.getByTestId('bot-handle-edit'));
    await user.type(screen.getByTestId('bot-owner-select'), USER_OWNER_ID);
    await user.click(screen.getByRole('button', { name: 'Assign owner' }));
    await user.click(screen.getByTestId('bot-peer-mode'));
    expect(peerNav).toEqual([BOT_ATLAS_ID]);
    await user.click(screen.getByTestId('bot-tasks-open'));
    expect(await screen.findByText('Weekly Report')).toBeInTheDocument();
    unmount();

    // B5: S10 ApprovalsInboxWithPeers takes no botId and fans out across all bots
    renderWithProviders(<ApprovalsInboxWithPeers />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'bot', act: 'read' },
        { obj: 'approval', act: 'read' },
        { obj: 'approval', act: 'answer' },
      ],
    });
    await user.click(await screen.findByTestId('approval-peer-request'));
    await user.click(await screen.findByTestId('peer-request-always'));
    expect(peerRequestFetches).toContain(BOT_ATLAS_ID);
    expect(peerRequestFetches).toContain(BOT_SCOUT_ID);
  });

  it('AC (R2-9): BotIdentityPanel preserves dirty owner edit across identity refetch and clears owner when switching to a bot with null owner_user_id', async () => {
    const user = userEvent.setup();
    let identityUpdated = false;
    let atlasGetCount = 0;
    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}` && input.method === 'GET') {
        atlasGetCount += 1;
        return jsonResponse({
          ...BOT_ATLAS,
          ...(identityUpdated ? { handle: 'atlas-v2', address: '@atlas-v2' } : {}),
          owner_user_id: USER_OWNER_ID,
        });
      }
      if (url.pathname === `/api/v1/bots/${BOT_SCOUT_ID}` && input.method === 'GET') {
        return jsonResponse({ ...BOT_SCOUT, owner_user_id: null });
      }
      if (url.pathname.endsWith('/peer-policy')) {
        return jsonResponse({ bot_id: BOT_ATLAS_ID, inbound_mode: 'approve_requests' });
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/identity` && input.method === 'PUT') {
        identityUpdated = true;
        return jsonResponse({ bot_id: BOT_ATLAS_ID, handle: 'atlas-v2', address: '@atlas-v2' });
      }
      return jsonResponse({}, 404);
    });

    const { rerender } = renderWithProviders(<BotIdentityPanel botId={BOT_ATLAS_ID} />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'bot', act: 'read' },
        { obj: 'bot', act: 'write' },
        { obj: 'bot', act: 'admin' },
      ],
    });

    const ownerInput = (await screen.findByTestId('bot-owner-select')) as HTMLInputElement;
    const handleInput = screen.getByLabelText('Bot handle') as HTMLInputElement;
    await waitFor(() => expect(ownerInput.value).toBe(USER_OWNER_ID));
    expect(handleInput.value).toBe('atlas');

    const draftOwner = '01J00000000000000000ACME99';
    await user.clear(ownerInput);
    await user.type(ownerInput, draftOwner);
    await user.click(screen.getByTestId('bot-handle-edit'));
    expect(await screen.findByText(/Updated handle to @atlas-v2/i)).toBeInTheDocument();
    await waitFor(() => expect(atlasGetCount).toBeGreaterThanOrEqual(2));
    await waitFor(() => expect(handleInput.value).toBe('atlas-v2'));
    expect(ownerInput.value).toBe(draftOwner);

    rerender(<BotIdentityPanel botId={BOT_SCOUT_ID} />);
    await waitFor(() => {
      expect((screen.getByTestId('bot-owner-select') as HTMLInputElement).value).toBe('');
    });
  });
});
