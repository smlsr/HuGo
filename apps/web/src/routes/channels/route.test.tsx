// Tests for WEB-CHANNELS (S19: Channel)
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import { AuthProvider, createAuthController, toPermissionSet } from '../../app/auth';
import { ChannelRoute } from './route';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json' },
  });
}

const OWNER_PERMS = [
  { obj: 'bot', act: 'read' },
  { obj: 'channel', act: 'read' },
  { obj: 'channel', act: 'write' },
];

const VIEWER_PERMS = [
  { obj: 'bot', act: 'read' },
  { obj: 'channel', act: 'read' },
];

function renderChannel(
  fetchImpl: typeof fetch,
  channelId = 'ch_ops',
  permissions: Array<{ obj: string; act: string }> = OWNER_PERMS,
) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });

  const { client, tokenStore } = createHugoApiClient({
    baseUrl: 'https://hugo.localtest.me',
    fetch: fetchImpl,
    allowCookieRefresh: false,
  });

  const authController = createAuthController({
    apiClient: client,
    tokenStore,
    initialState: {
      status: 'authenticated',
      user: {
        id: 'usr_owner',
        email: 'owner@acme.test',
        accountId: 'acc_acme',
      },
      permissions: toPermissionSet(permissions),
      permissionsLoaded: true,
    },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider client={client}>
        <AuthProvider controller={authController}>
          <ChannelRoute channelId={channelId} />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('WEB-CHANNELS S19 Channel', () => {
  it('AC1 & AC4 & AC6: exercises channel-send (routed bot reply), channel-members-save (2..6 bots), and channel-routing-pick', async () => {
    const user = userEvent.setup();
    const idempotencyKeys: string[] = [];

    const bots = [
      { id: 'bot_atlas', name: 'atlas' },
      { id: 'bot_scout', name: 'scout' },
      { id: 'bot_ledger', name: 'ledger' },
      { id: 'bot_relay', name: 'relay' },
    ];

    let channel: Record<string, unknown> = {
      id: 'ch_ops',
      name: 'ops',
      instructions: 'Daily operations channel.',
      routing: 'lead',
      lead_bot_id: 'bot_atlas',
      version: 1,
      conversation_id: 'conv_ops',
      members: [
        { member_kind: 'bot', member_id: 'bot_atlas' },
        { member_kind: 'bot', member_id: 'bot_scout' },
        { member_kind: 'bot', member_id: 'bot_ledger' },
      ],
    };

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      const method = req.method.toUpperCase();
      const idem = req.headers.get('Idempotency-Key');
      if (idem) idempotencyKeys.push(idem);

      if (url.pathname === '/api/v1/bots' && method === 'GET') {
        return jsonResponse({ items: bots });
      }
      if (url.pathname === '/api/v1/channels' && method === 'GET') {
        return jsonResponse({ items: [channel] });
      }
      if (url.pathname === '/api/v1/channels/ch_ops' && method === 'GET') {
        return jsonResponse(channel);
      }
      if (url.pathname === '/api/v1/conversations/conv_ops/messages' && method === 'GET') {
        return jsonResponse({
          items: [
            {
              id: 'msg_seed_1',
              bot_id: 'bot_atlas',
              kind: 'assistant',
              title: 'Welcome to #ops.',
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/channels/ch_ops/messages' && method === 'POST') {
        return jsonResponse({
          ...channel,
          message_id: 'msg_user_2',
          run_id: 'run_ops_2',
        });
      }
      if (url.pathname === '/api/v1/channels/ch_ops/members' && method === 'PUT') {
        const body = (await req.json()) as { members: unknown[] };
        channel = { ...channel, members: body.members, version: Number(channel.version) + 1 };
        return jsonResponse(channel);
      }
      if (url.pathname === '/api/v1/channels/ch_ops' && method === 'PATCH') {
        const body = (await req.json()) as Record<string, unknown>;
        channel = { ...channel, ...body, version: Number(channel.version) + 1 };
        return jsonResponse(channel);
      }
      return jsonResponse({}, 404);
    });

    renderChannel(fetchMock as unknown as typeof fetch);

    expect(await screen.findByTestId('screen-channel')).toBeInTheDocument();
    expect(screen.getByTestId('screen-channels')).toBeInTheDocument();
    expect(await screen.findByText('#ops')).toBeInTheDocument();
    expect(await screen.findByText('Welcome to #ops.')).toBeInTheDocument();

    // 1. channel-send -> sends @scout message and renders routed bot reply
    await user.type(screen.getByTestId('channel-message-input'), '@scout check open leads');
    await user.click(screen.getByTestId('channel-send'));
    const messagesList = await screen.findByTestId('channel-messages');
    expect(await within(messagesList).findByText('@scout check open leads')).toBeInTheDocument();
    expect(within(messagesList).getByText(/Routed to @scout/)).toBeInTheDocument();

    // 2. channel-members-save -> adds @relay (4 bots) and updates member list
    await user.click(screen.getByTestId('channel-member-toggle-bot_relay'));
    await user.click(screen.getByTestId('channel-members-save'));
    expect(await screen.findByText(/Members updated \(4 bots\)/)).toBeInTheDocument();

    // 3. channel-routing-pick -> switches routing to auto and shows saved status
    await user.selectOptions(screen.getByTestId('channel-routing-pick'), 'auto');
    expect(await screen.findByText(/Routing saved: Auto/)).toBeInTheDocument();

    expect(idempotencyKeys.length).toBeGreaterThanOrEqual(3);
  });

  it('AC2: hides channel-send, channel-members-save, and channel-routing-pick when getMyPermissions omits channel:write', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/bots') {
        return jsonResponse({
          items: [
            { id: 'bot_atlas', name: 'atlas' },
            { id: 'bot_scout', name: 'scout' },
          ],
        });
      }
      if (url.pathname === '/api/v1/channels') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/channels/ch_ops') {
        return jsonResponse({
          id: 'ch_ops',
          name: 'ops',
          routing: 'lead',
          lead_bot_id: 'bot_atlas',
          version: 1,
          conversation_id: 'conv_ops',
          members: [
            { member_kind: 'bot', member_id: 'bot_atlas' },
            { member_kind: 'bot', member_id: 'bot_scout' },
          ],
        });
      }
      if (url.pathname === '/api/v1/conversations/conv_ops/messages') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    renderChannel(fetchMock as unknown as typeof fetch, 'ch_ops', VIEWER_PERMS);

    expect(await screen.findByText('#ops')).toBeInTheDocument();
    expect(screen.queryByTestId('channel-send')).not.toBeInTheDocument();
    expect(screen.queryByTestId('channel-members-save')).not.toBeInTheDocument();
    expect(screen.queryByTestId('channel-routing-pick')).not.toBeInTheDocument();
  });

  it('AC3: renders empty, 403 error with Retry, and 503 offline states cleanly', async () => {
    const emptyFetch = vi.fn(async () => jsonResponse({ items: [] }));
    const emptyView = renderChannel(emptyFetch as unknown as typeof fetch, '');
    await waitFor(() => {
      expect(emptyView.container.querySelector('[data-state="empty"]')).not.toBeNull();
    });
    cleanup();

    let attempts = 0;
    const errorFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/channels/ch_ops') {
        attempts += 1;
        return jsonResponse({ detail: 'Forbidden: channel:read required.' }, 403);
      }
      return jsonResponse({ items: [] });
    });
    const user = userEvent.setup();
    const errView = renderChannel(errorFetch as unknown as typeof fetch, 'ch_ops');
    await waitFor(() => {
      expect(errView.container.querySelector('[data-state="error"]')).not.toBeNull();
    });
    await user.click(screen.getByTestId('channel-retry'));
    await waitFor(() => expect(attempts).toBeGreaterThanOrEqual(2));
    cleanup();

    const offlineFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/channels/ch_ops') {
        return jsonResponse({ code: 'bot_offline', detail: 'Device offline.' }, 503);
      }
      return jsonResponse({ items: [] });
    });
    const offlineView = renderChannel(offlineFetch as unknown as typeof fetch, 'ch_ops');
    await waitFor(() => {
      expect(offlineView.container.querySelector('[data-state="offline"]')).not.toBeNull();
    });
  });
});
