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

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
});

describe('CAP-COLLAB-UI-02 Agent DMs (S49), Bot Identity Panel (S05), and Peer Approvals (S10)', () => {
  it('AC1: Given a viewer without bot:write / bot:admin, when S49 loads, then peer-mode-select and decision controls are hidden', async () => {
    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots/atlas/dms') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/bots/atlas/peer-policy') {
        return jsonResponse({
          bot_id: 'atlas',
          inbound_mode: 'approve_requests',
          max_inbound_per_hour: 20,
          grants: [],
        });
      }
      if (url.pathname === '/api/v1/bots/atlas/peer-requests') {
        return jsonResponse({
          items: [
            {
              id: 'pr_1',
              from_address: '@scout',
              to_address: '@atlas',
              to_bot_id: 'atlas',
              channel: 'dm',
              preview: 'Need Q4 numbers',
              status: 'pending',
            },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(<AgentDmsScreen botId="atlas" />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'dm', act: 'read' },
        { obj: 'bot', act: 'read' },
      ],
    });

    expect(await screen.findByTestId('peer-mode-pill')).toHaveTextContent('Approve requests');
    expect(screen.queryByTestId('peer-mode-select')).not.toBeInTheDocument();
    expect(screen.queryByTestId('peer-request-allow-once')).not.toBeInTheDocument();
    expect(screen.queryByTestId('dm-new')).not.toBeInTheDocument();
  });

  it('AC2: Given a pending peer request, when owner clicks Allow once, then request clears and held message appears in DM; plus all S49 clickables', async () => {
    const user = userEvent.setup();
    let approved = false;
    let inboundMode = 'approve_requests';
    const grants = [
      { id: 'gr_1', bot_id: 'atlas', peer_address: '@ops', scope: 'dm', status: 'approved' },
    ];

    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots/atlas/dms' && input.method === 'GET') {
        return jsonResponse({
          items: [
            {
              id: 'dm_1',
              initiator: { address: '@scout', bot_id: 'scout' },
              recipient: { address: '@atlas', bot_id: 'atlas' },
              status: 'open',
              hop: 1,
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/dms/dm_1/messages' && input.method === 'GET') {
        return jsonResponse({
          items: approved
            ? [
                {
                  id: 'msg_1',
                  dm_id: 'dm_1',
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
      if (url.pathname === '/api/v1/bots/atlas/peer-policy' && input.method === 'GET') {
        return jsonResponse({
          bot_id: 'atlas',
          inbound_mode: inboundMode,
          max_inbound_per_hour: 20,
          grants,
          version: 1,
        });
      }
      if (url.pathname === '/api/v1/bots/atlas/peer-policy' && input.method === 'PUT') {
        const body = (await input.json()) as { inbound_mode: string; max_inbound_per_hour?: number };
        inboundMode = body.inbound_mode;
        return jsonResponse({
          bot_id: 'atlas',
          inbound_mode: inboundMode,
          max_inbound_per_hour: body.max_inbound_per_hour ?? 20,
          grants,
          version: 2,
        });
      }
      if (url.pathname === '/api/v1/bots/atlas/peer-requests' && input.method === 'GET') {
        return jsonResponse({
          items: approved
            ? []
            : [
                {
                  id: 'pr_1',
                  dm_id: 'dm_1',
                  from_address: '@scout',
                  to_address: '@atlas',
                  to_bot_id: 'atlas',
                  channel: 'dm',
                  preview: 'Held question now delivered!',
                  status: 'pending',
                },
              ],
        });
      }
      if (url.pathname === '/api/v1/peer-requests/pr_1/decision' && input.method === 'POST') {
        approved = true;
        return jsonResponse({
          id: 'pr_1',
          dm_id: 'dm_1',
          from_address: '@scout',
          to_bot_id: 'atlas',
          channel: 'dm',
          status: 'approved',
          decision: 'allow_once',
        });
      }
      if (url.pathname === '/api/v1/addresses/resolve') {
        return jsonResponse({ address: '@scout', kind: 'bot', id: 'scout' });
      }
      if (url.pathname === '/api/v1/dms' && input.method === 'POST') {
        return jsonResponse(
          {
            dm: {
              id: 'dm_2',
              initiator: { address: '@atlas', bot_id: 'atlas' },
              recipient: { address: '@scout', bot_id: 'scout' },
              status: 'pending_approval',
            },
            delivery: 'pending_approval',
          },
          201,
        );
      }
      if (url.pathname === '/api/v1/dms/dm_1/messages' && input.method === 'POST') {
        return jsonResponse(
          { id: 'msg_2', dm_id: 'dm_1', from_address: 'owner@acme.test', intent: 'result', text: 'Go ahead', delivery: 'delivered' },
          201,
        );
      }
      if (url.pathname === '/api/v1/dms/dm_1/close' && input.method === 'POST') {
        return jsonResponse({
          id: 'dm_1',
          initiator: { address: '@scout', bot_id: 'scout' },
          recipient: { address: '@atlas', bot_id: 'atlas' },
          status: 'closed',
        });
      }
      if (url.pathname === '/api/v1/bots/atlas/peer-grants/gr_1' && input.method === 'DELETE') {
        grants.length = 0;
        return new Response(null, { status: 204 });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(<AgentDmsScreen botId="atlas" />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'dm', act: 'read' },
        { obj: 'dm', act: 'write' },
        { obj: 'bot', act: 'read' },
        { obj: 'bot', act: 'write' },
        { obj: 'bot', act: 'admin' },
      ],
    });

    // Click Allow once on pending peer request -> card clears & held message appears in DM
    await user.click(await screen.findByTestId('peer-request-allow-once'));
    await waitFor(() => {
      expect(screen.queryByTestId('peer-request-card')).not.toBeInTheDocument();
    });
    expect(await screen.findByText('Held question now delivered!')).toBeInTheDocument();

    // Open new DM -> shows "Waiting for approval" when held
    await user.click(screen.getByTestId('dm-new'));
    await user.type(screen.getByLabelText('To address'), '@scout');
    await user.type(screen.getByLabelText('DM message text'), 'Ping');
    await user.click(screen.getByTestId('dm-new-submit'));
    expect(await screen.findByTestId('dm-delivery-status')).toHaveTextContent('Waiting for approval');

    // Select DM row, send reply, close DM
    await user.click(screen.getByTestId('dm-row'));
    await user.type(screen.getByLabelText('Reply in DM'), 'Go ahead');
    await user.click(screen.getByTestId('dm-send'));
    await user.click(screen.getByTestId('dm-close'));
    await user.click(await screen.findByTestId('dm-close-confirm'));

    // Change peer mode, max inbound, and revoke standing grant
    await user.selectOptions(screen.getByTestId('peer-mode-select'), 'allow_all');
    expect(await screen.findByTestId('peer-mode-pill')).toHaveTextContent('Allow all');
    await user.click(screen.getByTestId('peer-grant-revoke'));
    await user.click(await screen.findByTestId('peer-grant-revoke-confirm'));
  });

  it('exercises S05 BotIdentityPanel and S10 ApprovalsInboxWithPeers clickables', async () => {
    const user = userEvent.setup();
    const peerNav: string[] = [];

    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots/atlas/peer-policy') {
        return jsonResponse({ bot_id: 'atlas', inbound_mode: 'approve_requests' });
      }
      if (url.pathname === '/api/v1/bots/atlas/identity' && input.method === 'PUT') {
        return jsonResponse({ bot_id: 'atlas', handle: 'atlas-ops', address: '@atlas-ops' });
      }
      if (url.pathname === '/api/v1/bots/atlas/owner' && input.method === 'PUT') {
        return jsonResponse({ bot_id: 'atlas', handle: 'atlas-ops', owner_user_id: 'usr_2' });
      }
      if (url.pathname === '/api/v1/bots/atlas/tasks') {
        return jsonResponse({
          items: [
            {
              bot_id: 'atlas',
              task_slug: 'weekly',
              task_name: 'Weekly Report',
              address: '@atlas/weekly',
              kind: 'routine',
              status: 'active',
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/bots/atlas/peer-requests') {
        return jsonResponse({
          items: [
            {
              id: 'pr_10',
              from_address: '@scout',
              to_address: '@atlas',
              to_bot_id: 'atlas',
              channel: 'dm',
              preview: 'Can I hand off this ticket?',
              status: 'pending',
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/peer-requests/pr_10/decision') {
        return jsonResponse({ id: 'pr_10', from_address: '@scout', to_bot_id: 'atlas', channel: 'dm', status: 'approved', decision: 'always_allow' });
      }
      return jsonResponse({}, 404);
    });

    const { unmount } = renderWithProviders(
      <BotIdentityPanel botId="atlas" onNavigatePeer={(b) => peerNav.push(b)} />,
      {
        fetchImpl: fetchMock as unknown as typeof fetch,
        permissions: [
          { obj: 'bot', act: 'read' },
          { obj: 'bot', act: 'write' },
          { obj: 'bot', act: 'admin' },
        ],
      },
    );

    await user.click(await screen.findByTestId('bot-handle-edit'));
    await user.type(screen.getByTestId('bot-owner-select'), 'usr_2');
    await user.click(screen.getByRole('button', { name: 'Assign owner' }));
    await user.click(screen.getByTestId('bot-peer-mode'));
    expect(peerNav).toEqual(['atlas']);
    await user.click(screen.getByTestId('bot-tasks-open'));
    expect(await screen.findByText('Weekly Report')).toBeInTheDocument();
    unmount();

    // S10 Approvals peer request card
    renderWithProviders(<ApprovalsInboxWithPeers botId="atlas" />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [{ obj: 'approval', act: 'decide' }],
    });
    await user.click(await screen.findByTestId('approval-peer-request'));
    await user.click(await screen.findByTestId('peer-request-always'));
  });
});
