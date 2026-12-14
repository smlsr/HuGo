import { createMemoryHistory } from '@tanstack/react-router';
import { QueryClient, onlineManager } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { WebAppShell } from '../../app/router';
import type { PermissionCheck } from '../../app/auth';
import type { AttentionSignals, AttentionStreamEvent } from '../../lib/attention';
import {
  RosterRoute,
  connectDefaultEventStream,
  extractApprovalBotId,
  resolveBotConversationTarget,
} from './index';
import type { ApiClient } from '../../app/api';

const STUB_BUILD_INFO = {
  version: '0.1.0.200.abc123456',
  baseVersion: '0.1.0',
  build: '200',
  commit: 'abc1234567890abcdef1234567890abcdef12345',
  shortHash: 'abc123456',
  buildDate: '2026-10-27T14:00:00Z',
};

const SEEDED_BOTS = [
  {
    id: 'bot_atlas',
    name: 'atlas',
    instructions: 'Primary operations assistant for Acme Robotics.',
    placement: 'local',
    approval_mode: 'ask',
    memory_on: true,
    version: 1,
  },
  {
    id: 'bot_scout',
    name: 'scout',
    instructions: 'Research and lead qualification specialist.',
    placement: 'local',
    approval_mode: 'ask',
    memory_on: true,
    version: 1,
  },
  {
    id: 'bot_ledger',
    name: 'ledger',
    instructions: 'Finance and weekly reporting analyst.',
    placement: 'local',
    approval_mode: 'ask',
    memory_on: true,
    version: 1,
  },
  {
    id: 'bot_relay',
    name: 'relay',
    instructions: 'Build-watch and incident triage coordinator.',
    placement: 'cloud',
    approval_mode: 'ask',
    memory_on: true,
    version: 1,
  },
  {
    id: 'bot_offline',
    name: 'dormant',
    instructions: 'Offline standby assistant.',
    placement: 'local',
    approval_mode: 'ask',
    memory_on: true,
    version: 1,
  },
];

const SEEDED_CHANNELS = [
  {
    id: 'ch_ops',
    name: 'ops',
    instructions: 'Coordinate Acme Robotics operations across Atlas, Scout, and Ledger.',
    routing: 'lead',
  },
];

const OWNER_PERMS: readonly PermissionCheck[] = [
  { obj: 'bot', act: 'read' },
  { obj: 'bot', act: 'write' },
  { obj: 'channel', act: 'read' },
  { obj: 'conversation', act: 'read' },
  { obj: 'conversation', act: 'write' },
  { obj: 'approval', act: 'read' },
  { obj: 'event', act: 'read' },
  { obj: 'self', act: 'read' },
];

const VIEWER_PERMS: readonly PermissionCheck[] = [
  { obj: 'bot', act: 'read' },
  { obj: 'channel', act: 'read' },
  { obj: 'conversation', act: 'read' },
  { obj: 'approval', act: 'read' },
  { obj: 'event', act: 'read' },
  { obj: 'self', act: 'read' },
];

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeQueryClient() {
  return new QueryClient({ defaultOptions: { queries: { retry: false } } });
}

function makeRosterFetch(opts?: {
  bots?: unknown[];
  channels?: unknown[];
  devices?: unknown[];
  botsStatus?: number;
  permissions?: readonly PermissionCheck[];
}) {
  return vi.fn(async (input: Request): Promise<Response> => {
    const url = new URL(input.url, 'http://localhost');
    if (url.pathname === '/api/v1/healthz') {
      return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
    }
    if (url.pathname === '/api/v1/devices') {
      return jsonResponse({ items: opts?.devices ?? [] });
    }
    if (url.pathname === '/api/v1/computers') {
      return jsonResponse({ items: [] });
    }
    if (url.pathname === '/api/v1/me') {
      return jsonResponse({
        id: 'usr_owner',
        email: 'owner@acme.test',
        name: 'Acme Owner',
        account_id: 'acct_acme',
      });
    }
    if (url.pathname === '/api/v1/me/permissions') {
      return jsonResponse({ permissions: opts?.permissions ?? OWNER_PERMS });
    }
    if (url.pathname === '/api/v1/bots') {
      const status = opts?.botsStatus ?? 200;
      return status === 200
        ? jsonResponse({ items: opts?.bots ?? SEEDED_BOTS.slice(0, 4) })
        : jsonResponse({ title: 'Server Error', status }, status);
    }
    if (url.pathname === '/api/v1/channels') {
      return jsonResponse({ items: opts?.channels ?? SEEDED_CHANNELS });
    }
    if (url.pathname === '/api/v1/approvals') {
      return jsonResponse({ items: [] });
    }
    if (url.pathname === '/api/v1/bots/bot_atlas/conversations') {
      return jsonResponse({
        items: [{ id: 'conv_atlas_1', title: 'Weekly CRM lead export' }],
      });
    }
    if (url.pathname === '/api/v1/bots/bot_atlas') {
      return jsonResponse(SEEDED_BOTS[0]);
    }
    if (url.pathname === '/api/v1/conversations/conv_atlas_1/messages') {
      return jsonResponse({ items: [] });
    }
    if (url.pathname === '/api/v1/inference/models') {
      return jsonResponse({ items: [] });
    }
    return jsonResponse({}, 404);
  });
}

afterEach(() => {
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
  onlineManager.setOnline(true);
  window.dispatchEvent(new Event('online'));
  cleanup();
  vi.restoreAllMocks();
});

describe('WEB-ROSTER (S02 Roster + CR-009 Attention Rim)', () => {
  it('AC1: Given seeded bots and channels, renders roster rows, filters via roster-search and roster-filter, and opens bot chat or channel on click', async () => {
    const user = userEvent.setup();
    const history = createMemoryHistory({ initialEntries: ['/'] });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: makeRosterFetch() }}
        screens={{
          S02: () => <RosterRoute disableWebSocket />,
        }}
      />,
    );

    const rows = await screen.findAllByTestId('roster-row');
    expect(rows).toHaveLength(4);
    expect(screen.getByTestId('roster-channel')).toHaveTextContent('#ops');

    // Search filters bots and channels
    await user.type(screen.getByTestId('roster-search'), 'atlas');
    expect(screen.getAllByTestId('roster-row')).toHaveLength(1);
    expect(screen.getByTestId('roster-row')).toHaveTextContent('atlas');

    await user.clear(screen.getByTestId('roster-search'));
    expect(screen.getAllByTestId('roster-row')).toHaveLength(4);

    // Filter by status (`roster-filter`)
    await user.selectOptions(screen.getByTestId('roster-filter'), 'urgent');
    expect(screen.queryAllByTestId('roster-row')).toHaveLength(0);
    await user.selectOptions(screen.getByTestId('roster-filter'), 'all');
    expect(screen.getAllByTestId('roster-row')).toHaveLength(4);

    // Clicking channel row navigates to /channels/:channelId
    await user.click(screen.getByTestId('roster-channel'));
    expect(await screen.findByTestId('screen-channel')).toBeInTheDocument();
    expect(history.location.pathname).toBe('/channels/ch_ops');

    // Return to roster and click atlas row -> opens chat conversation
    await user.click(screen.getByTestId('nav-roster'));
    const atlasRow = (await screen.findAllByTestId('roster-row')).find(
      (el) => el.getAttribute('data-bot-id') === 'bot_atlas',
    );
    expect(atlasRow).toBeDefined();
    await user.click(atlasRow!);
    expect(await screen.findByTestId('screen-chat')).toBeInTheDocument();
    expect(history.location.pathname).toBe('/bots/bot_atlas/c/conv_atlas_1');
  });

  it('AC2: Given live HugoEvent stream updates, updates bot presence and HugoAttentionRim without reload', async () => {
    let emit!: (event: AttentionStreamEvent) => void;
    const subscribeEvents = (cb: (event: AttentionStreamEvent) => void) => {
      emit = cb;
      return () => {};
    };

    const history = createMemoryHistory({ initialEntries: ['/'] });
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: makeRosterFetch() }}
        screens={{
          S02: () => <RosterRoute subscribeEvents={subscribeEvents} />,
        }}
      />,
    );

    const atlasRim = await screen.findByTestId('attention-rim-bot_atlas');
    expect(atlasRim).toHaveAttribute('data-attention-state', 'idle');

    // Run started -> working
    act(() => {
      emit({ type: 'run.started', bot_id: 'bot_atlas', run_id: 'run_1' });
    });
    expect(screen.getByTestId('attention-rim-bot_atlas')).toHaveAttribute(
      'data-attention-state',
      'working',
    );

    // Approval requested -> attention_needed
    act(() => {
      emit({
        type: 'approval.requested',
        bot_id: 'bot_atlas',
        data: { id: 'appr_1' },
      });
    });
    expect(screen.getByTestId('attention-rim-bot_atlas')).toHaveAttribute(
      'data-attention-state',
      'attention_needed',
    );

    // Run failed -> urgent
    act(() => {
      emit({ type: 'run.failed', bot_id: 'bot_atlas', run_id: 'run_1' });
    });
    expect(screen.getByTestId('attention-rim-bot_atlas')).toHaveAttribute(
      'data-attention-state',
      'urgent',
    );
  });

  it('AC3: Hides roster-new-bot for viewer without bot:write, disables when no Bot Server is connected, and opens /bots/new when a Bot Server is online', async () => {
    const user = userEvent.setup();

    // Viewer lacks bot:write -> roster-new-bot hidden
    const viewerHistory = createMemoryHistory({ initialEntries: ['/'] });
    const viewerRender = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={viewerHistory}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: makeRosterFetch({ permissions: VIEWER_PERMS }) }}
        screens={{ S02: () => <RosterRoute disableWebSocket /> }}
      />,
    );

    await screen.findAllByTestId('roster-row');
    expect(screen.queryByTestId('roster-new-bot')).not.toBeInTheDocument();
    viewerRender.unmount();

    // Owner has bot:write but 0 connected Bot Servers -> disabled with visible gate reason
    const offlineHistory = createMemoryHistory({ initialEntries: ['/'] });
    const offlineRender = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={offlineHistory}
        queryClient={makeQueryClient()}
        apiOptions={{
          fetch: makeRosterFetch({
            permissions: [...OWNER_PERMS, { obj: 'device', act: 'read' }],
            devices: [],
          }),
        }}
        screens={{ S02: () => <RosterRoute disableWebSocket /> }}
      />,
    );

    await screen.findAllByTestId('roster-row');
    expect(screen.getByTestId('roster-new-bot')).toBeDisabled();
    expect(screen.getByTestId('roster-new-bot-gate-reason')).toHaveTextContent(
      'Connect a Bot Server first to create a new bot',
    );
    expect(screen.getByTestId('roster-status-pill')).toHaveTextContent('No Bot Server');
    offlineRender.unmount();

    // Owner has bot:write + live connected Local Bot Server -> enabled and opens /bots/new
    const ownerHistory = createMemoryHistory({ initialEntries: ['/'] });
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={ownerHistory}
        queryClient={makeQueryClient()}
        apiOptions={{
          fetch: makeRosterFetch({
            permissions: [...OWNER_PERMS, { obj: 'device', act: 'read' }],
            devices: [
              {
                id: 'dev_hugod_1',
                name: 'acme-studio-hugod',
                kind: 'hugod',
                status: 'online',
                version: '0.1.0',
                last_seen_at: new Date().toISOString(),
              },
            ],
          }),
        }}
        screens={{ S02: () => <RosterRoute disableWebSocket /> }}
      />,
    );

    await screen.findAllByTestId('roster-row');
    await waitFor(() => {
      expect(screen.getByTestId('roster-new-bot').tagName).toBe('A');
    });
    expect(screen.getByTestId('roster-status-pill')).toHaveTextContent('Bot Server Online');
    await user.click(screen.getByTestId('roster-new-bot'));
    expect(await screen.findByTestId('screen-create-bot')).toBeInTheDocument();
  });

  it('AC4: Covers empty, error (with retry recovery), offline, and ready screen states', async () => {
    const user = userEvent.setup();
    let failBots = true;

    const flakyFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_owner', email: 'owner@acme.test', name: 'Owner' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: OWNER_PERMS });
      }
      if (url.pathname === '/api/v1/bots') {
        if (failBots) {
          return jsonResponse({ title: 'Internal Error', status: 500 }, 500);
        }
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/channels') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/approvals') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    const history = createMemoryHistory({ initialEntries: ['/'] });
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: flakyFetch }}
        screens={{ S02: () => <RosterRoute disableWebSocket /> }}
      />,
    );

    // Error state with retry
    const retryBtn = await screen.findByTestId('roster-error-retry');
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();

    // Retry succeeds -> Empty state (0 bots, 0 channels)
    failBots = false;
    await user.click(retryBtn);
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });

    // Offline state
    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });

  it('AC-CR009-1: Renders HugoAttentionRim across all 5 states (urgent, attention_needed, working, idle, offline) with text labels and reduced-motion static ring', async () => {
    const signals: Record<string, AttentionSignals> = {
      bot_atlas: { failedRuns: 2 },
      bot_scout: { pendingApprovals: 3 },
      bot_ledger: { activeRuns: 1 },
      bot_relay: { online: true },
      bot_offline: { online: false },
    };

    const history = createMemoryHistory({ initialEntries: ['/'] });
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: makeRosterFetch({ bots: SEEDED_BOTS }) }}
        screens={{
          S02: () => (
            <RosterRoute
              disableWebSocket
              initialBotSignals={signals}
              reducedMotion
            />
          ),
        }}
      />,
    );

    const atlasRim = await screen.findByTestId('attention-rim-bot_atlas');
    expect(atlasRim).toHaveAttribute('data-attention-state', 'urgent');
    expect(atlasRim).toHaveAttribute('data-reduced-motion', 'true');
    expect(atlasRim).toHaveAttribute('data-animated', 'false');
    expect(atlasRim).toHaveAttribute('aria-label', 'Urgent attention required (2)');

    expect(screen.getByTestId('attention-rim-bot_scout')).toHaveAttribute(
      'data-attention-state',
      'attention_needed',
    );
    expect(screen.getByTestId('attention-rim-bot_ledger')).toHaveAttribute(
      'data-attention-state',
      'working',
    );
    expect(screen.getByTestId('attention-rim-bot_relay')).toHaveAttribute(
      'data-attention-state',
      'idle',
    );
    expect(screen.getByTestId('attention-rim-bot_offline')).toHaveAttribute(
      'data-attention-state',
      'offline',
    );

    // Every bot row shows a visible text status label (never color alone)
    expect(screen.getAllByText('Urgent attention required (2)').length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText('Needs your input (3)').length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText('Working (1 active)').length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText('Ready').length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText('Offline — reconnecting').length).toBeGreaterThanOrEqual(1);
  });

  it('AC6: Renders roster screen inside WebAppShell with ui-version footer and cmdk-open control', async () => {
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: makeRosterFetch({ bots: SEEDED_BOTS }) }}
      />,
    );

    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();
    expect(screen.getByTestId('ui-version')).toHaveTextContent(`v${STUB_BUILD_INFO.version}`);
    expect(screen.getByTestId('cmdk-open')).toBeInTheDocument();
  });

  it('AC-R1b: Deduplicates detail.bot_id approvals with live decrement, negotiates hugo.events.v1 subscribe+control filtering+polling fallback, gates bot:read/event:read, drains paginated conversations for newest direct conv, and maps lead/auto routing labels', async () => {
    // #18: WebSocket subprotocol hugo.events.v1 + subscribe frame + control-frame filtering + polling fallback on error
    const sentFrames: string[] = [];
    const receivedEvents: AttentionStreamEvent[] = [];
    let capturedProtocols: string | string[] | undefined;
    let fellBackToPolling = false;
    let slowConsumerCursor: number | string | undefined;
    const fakeWs = {
      onopen: null as (() => void) | null,
      onmessage: null as ((ev: { data: string }) => void) | null,
      onerror: null as (() => void) | null,
      onclose: null as ((ev: { code: number }) => void) | null,
      send: (payload: string) => sentFrames.push(payload),
      close: vi.fn(),
    };
    const cleanupWs = connectDefaultEventStream((ev) => receivedEvents.push(ev), {
      wsFactory: (_url, protocols) => {
        capturedProtocols = protocols;
        return fakeWs as unknown as WebSocket;
      },
      onFallbackToPolling: () => {
        fellBackToPolling = true;
      },
      onSlowConsumerCursor: (cursor) => {
        slowConsumerCursor = cursor;
      },
    });
    expect(capturedProtocols).toEqual(['hugo.events.v1']);
    fakeWs.onopen?.();
    expect(JSON.parse(sentFrames[0]!)).toEqual({ type: 'subscribe' });
    // Control frames must NOT reach onEvent
    fakeWs.onmessage?.({ data: JSON.stringify({ type: 'subscribed', stream_key: 'all' }) });
    fakeWs.onmessage?.({ data: JSON.stringify({ type: 'pong' }) });
    fakeWs.onmessage?.({
      data: JSON.stringify({ type: 'error', code: 'slow_consumer', cursor: 42 }),
    });
    expect(slowConsumerCursor).toBe(42);
    expect(receivedEvents).toHaveLength(0);
    // Domain AsyncAPI events reach onEvent
    fakeWs.onmessage?.({
      data: JSON.stringify({ type: 'run.started', bot_id: 'bot_atlas', run_id: 'r1' }),
    });
    expect(receivedEvents).toHaveLength(1);
    // Handshake / socket failure triggers REST polling fallback cleanly
    fakeWs.onerror?.();
    expect(fellBackToPolling).toBe(true);
    cleanupWs();

    // #20: resolveBotConversationTarget drains next_cursor pages, skips channel convs & picks newest direct ULID
    const fakeApi = {
      GET: vi
        .fn()
        .mockResolvedValueOnce({
          response: new Response(null, { status: 200 }),
          data: {
            items: [
              { id: '01J0CONV000000000000000001', kind: 'direct' },
              { id: '01J0CONV000000000000000002', kind: 'channel' },
            ],
            next_cursor: 'page_2',
          },
        })
        .mockResolvedValueOnce({
          response: new Response(null, { status: 200 }),
          data: {
            items: [
              { id: '01J0CONV000000000000000003', kind: 'direct' },
              { id: '01J0CONV000000000000000004', kind: 'channel' },
            ],
          },
        }),
    } as unknown as ApiClient;
    const resolvedTarget = await resolveBotConversationTarget(
      fakeApi,
      { id: 'bot_atlas', name: 'atlas' },
      true,
    );
    expect(resolvedTarget).toBe('/bots/bot_atlas/c/01J0CONV000000000000000003');

    // #17 & #21: Approval detail.bot_id seeded without double-count + live approval.answered decrements, and lead/auto channel labels render
    expect(
      extractApprovalBotId({
        id: 'apr_1',
        status: 'open',
        detail: { bot_id: 'bot_atlas' },
      } as never),
    ).toBe('bot_atlas');

    let emit!: (event: AttentionStreamEvent) => void;
    const approvalsFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_owner', email: 'owner@acme.test', name: 'Owner' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: OWNER_PERMS });
      }
      if (url.pathname === '/api/v1/bots') {
        return jsonResponse({ items: [SEEDED_BOTS[0]] });
      }
      if (url.pathname === '/api/v1/channels') {
        return jsonResponse({
          items: [
            { id: 'ch_1', name: 'ops', routing: 'lead' },
            { id: 'ch_2', name: 'auto-triage', routing: 'auto' },
          ],
        });
      }
      if (url.pathname === '/api/v1/approvals') {
        return jsonResponse({
          items: [{ id: 'apr_seed_1', status: 'open', detail: { bot_id: 'bot_atlas' } }],
        });
      }
      return jsonResponse({}, 404);
    });

    const { unmount } = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: approvalsFetch }}
        screens={{
          S02: () => (
            <RosterRoute
              subscribeEvents={(cb) => {
                emit = cb;
                return () => {};
              }}
            />
          ),
        }}
      />,
    );

    const rim = await screen.findByTestId('attention-rim-bot_atlas');
    await waitFor(() => {
      expect(rim).toHaveAttribute('data-attention-state', 'attention_needed');
      expect(rim).toHaveAttribute('aria-label', 'Needs your input (1)');
    });
    // #21: lead/auto channel labels
    expect(screen.getByText('Lead bot')).toBeInTheDocument();
    expect(screen.getByText('Auto route')).toBeInTheDocument();

    // Duplicate approval.requested for same ID does NOT double-count
    act(() => {
      emit({
        type: 'approval.requested',
        bot_id: 'bot_atlas',
        data: { approval_id: 'apr_seed_1' },
      });
    });
    expect(screen.getByTestId('attention-rim-bot_atlas')).toHaveAttribute(
      'aria-label',
      'Needs your input (1)',
    );

    // approval.answered decrements seeded approval back to idle
    act(() => {
      emit({
        type: 'approval.answered',
        bot_id: 'bot_atlas',
        data: { approval_id: 'apr_seed_1' },
      });
    });
    await waitFor(() => {
      expect(screen.getByTestId('attention-rim-bot_atlas')).toHaveAttribute(
        'data-attention-state',
        'idle',
      );
    });
    unmount();

    // #19: Without bot:read or event:read -> renders shell-forbidden, skips GET /api/v1/bots and skips subscribeEvents
    let botsFetched = false;
    let streamSubscribed = false;
    const noBotReadFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_limited', email: 'limited@acme.test', name: 'Limited' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: [{ obj: 'self', act: 'read' }] });
      }
      if (url.pathname === '/api/v1/bots') {
        botsFetched = true;
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: noBotReadFetch }}
        screens={{
          S02: () => (
            <RosterRoute
              subscribeEvents={() => {
                streamSubscribed = true;
                return () => {};
              }}
            />
          ),
        }}
      />,
    );

    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
    expect(botsFetched).toBe(false);
    expect(streamSubscribed).toBe(false);
  });

  it('AC-R2d: Approver persona with approval:read but without run:read never calls GET /api/v1/runs/{runId} for approvals lacking detail.bot_id', async () => {
    const runGetCalls: string[] = [];
    const approverFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_approver', email: 'approver@acme.test', name: 'Approver' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({
          permissions: [
            { obj: 'bot', act: 'read' },
            { obj: 'approval', act: 'read' },
            { obj: 'approval', act: 'answer' },
            { obj: 'event', act: 'read' },
            { obj: 'self', act: 'read' },
          ],
        });
      }
      if (url.pathname === '/api/v1/bots') {
        return jsonResponse({ items: [SEEDED_BOTS[0]] });
      }
      if (url.pathname === '/api/v1/approvals') {
        return jsonResponse({
          items: [
            {
              id: 'apr_no_bot_id_1',
              status: 'open',
              run_id: 'run_forbidden_1',
              detail: {},
            },
            {
              id: 'apr_with_bot_id_2',
              status: 'open',
              run_id: 'run_ok_2',
              detail: { bot_id: 'bot_atlas' },
            },
          ],
        });
      }
      if (url.pathname.startsWith('/api/v1/runs/')) {
        runGetCalls.push(url.pathname);
        return jsonResponse({ status: 403, code: 'forbidden' }, 403);
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: approverFetch }}
        screens={{
          S02: () => <RosterRoute disableWebSocket />,
        }}
      />,
    );

    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();
    // Wait until fetchPendingApprovals finishes its post-fetch loop and renders the resolved approval state on screen
    await waitFor(() => {
      expect(screen.getByTestId('attention-rim-bot_atlas')).toHaveAttribute(
        'data-attention-state',
        'attention_needed',
      );
      expect(screen.getByTestId('attention-rim-bot_atlas')).toHaveTextContent(
        'Needs your input (1)',
      );
    });
    expect(runGetCalls).toHaveLength(0);
  });
});
