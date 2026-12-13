import { useCallback, useEffect, useMemo, useState, type CSSProperties } from 'react';
import { Link, useNavigate } from '@tanstack/react-router';
import {
  Card,
  CardContent,
  Input,
  ScreenState,
  StatusPill,
  getBotAccentVar,
  type BotIdentityColor,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import {
  AttentionEventTracker,
  HugoAttentionRim,
  computeAttentionState,
  formatAttentionTabTitle,
  mergeAttentionSnapshots,
  type AttentionSignals,
  type AttentionSnapshot,
  type AttentionState,
  type AttentionStreamEvent,
} from '../../lib/attention';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import { setEventStreamState, useRuntimeConnectivity } from '../../shell/runtimeStatus';
import {
  useOpenBotConversationMutation,
  useRosterApprovalsQuery,
  useRosterBotsQuery,
  useRosterChannelsQuery,
  type Approval,
  type Bot,
  type Channel,
} from './queries';

export type RosterEventSubscriber = (
  onEvent: (event: AttentionStreamEvent) => void,
) => () => void;

export interface RosterRouteProps {
  /** Optional custom event subscription (tests inject a deterministic live stream). */
  subscribeEvents?: RosterEventSubscriber;
  /** Optional initial per-bot attention signals (e.g. from test harness or server hydration). */
  initialBotSignals?: Readonly<Record<string, AttentionSignals>>;
  /** Optional reduced-motion override for deterministic rim rendering tests. */
  reducedMotion?: boolean;
  /** Disable automatic WebSocket event stream connection (useful in isolated tests). */
  disableWebSocket?: boolean;
}

const IDENTITY_PALETTE: readonly BotIdentityColor[] = [
  'teal',
  'indigo',
  'emerald',
  'sky',
  'violet',
  'amber',
  'coral',
  'rose',
] as const;

function pickBotIdentity(bot: Bot): BotIdentityColor {
  const key = bot.id ?? bot.name ?? 'bot';
  let hash = 0;
  for (let i = 0; i < key.length; i += 1) {
    hash = (hash * 31 + key.charCodeAt(i)) | 0;
  }
  const index = Math.abs(hash) % IDENTITY_PALETTE.length;
  return IDENTITY_PALETTE[index] ?? 'teal';
}

function statusToneForAttention(state: AttentionState): StatusTone {
  switch (state) {
    case 'urgent':
      return 'error';
    case 'attention_needed':
      return 'warn';
    case 'working':
      return 'info';
    case 'idle':
      return 'ok';
    case 'offline':
      return 'idle';
    default: {
      const _exhaustive: never = state;
      return _exhaustive;
    }
  }
}

function routingLabel(routing: Channel['routing']): string {
  switch (routing) {
    case 'lead':
      return 'Lead bot';
    case 'auto':
      return 'Auto route';
    default:
      return 'Channel';
  }
}

const CONTROL_FRAME_TYPES = new Set([
  'subscribed',
  'unsubscribed',
  'pong',
  'ping',
  'error',
]);

export const ROSTER_POLLING_FALLBACK_MS = 15_000;

export interface EventStreamConnectOptions {
  wsFactory?: (url: string, protocols?: string | string[]) => WebSocket;
  since?: number | string;
  onConnected?: () => void;
  onFallbackToPolling?: () => void;
  onSlowConsumerCursor?: (cursor: number | string) => void;
}

/**
 * Connects to `GET /api/v1/events` with subprotocol `hugo.events.v1`, sends
 * `{"type":"subscribe"}` on open, filters control frames (`subscribed`,
 * `unsubscribed`, `pong`, `error`) out of domain `onEvent` callbacks, and
 * triggers `onFallbackToPolling` when the browser WebSocket handshake fails
 * (e.g. HTTP 401/1006 while browser WS auth is tracked under G-048).
 */
export function connectDefaultEventStream(
  onEvent: (event: AttentionStreamEvent) => void,
  options: EventStreamConnectOptions = {},
): () => void {
  const { wsFactory, since, onConnected, onFallbackToPolling, onSlowConsumerCursor } = options;
  if (
    !wsFactory &&
    (typeof window === 'undefined' || typeof WebSocket === 'undefined')
  ) {
    onFallbackToPolling?.();
    return () => {};
  }
  const protocol =
    typeof window !== 'undefined' && window.location.protocol === 'https:'
      ? 'wss:'
      : 'ws:';
  const host =
    typeof window !== 'undefined' && window.location.host
      ? window.location.host
      : 'localhost';
  const url = `${protocol}//${host}/api/v1/events`;
  let ws: WebSocket | null = null;
  let closedByCaller = false;
  try {
    ws = wsFactory
      ? wsFactory(url, ['hugo.events.v1'])
      : new WebSocket(url, ['hugo.events.v1']);
    ws.onopen = () => {
      onConnected?.();
      try {
        const subscribeFrame: Record<string, unknown> = { type: 'subscribe' };
        if (since !== undefined) {
          subscribeFrame.since = since;
        }
        ws?.send(JSON.stringify(subscribeFrame));
      } catch {
        // Ignore send errors on closing sockets.
      }
    };
    ws.onmessage = (message) => {
      if (typeof message.data !== 'string') return;
      try {
        const parsed = JSON.parse(message.data) as Record<string, unknown>;
        if (!parsed || typeof parsed.type !== 'string') {
          return;
        }
        if (parsed.type === 'error') {
          if (
            parsed.code === 'slow_consumer' &&
            (typeof parsed.cursor === 'number' || typeof parsed.cursor === 'string')
          ) {
            onSlowConsumerCursor?.(parsed.cursor);
          }
          return;
        }
        if (CONTROL_FRAME_TYPES.has(parsed.type)) {
          return;
        }
        onEvent(parsed as unknown as AttentionStreamEvent);
      } catch {
        // Ignore malformed frames without breaking the stream.
      }
    };
    ws.onerror = () => {
      if (!closedByCaller) {
        onFallbackToPolling?.();
      }
    };
    ws.onclose = (ev) => {
      if (!closedByCaller) {
        // Close 4429 = slow_consumer eviction; otherwise fall back cleanly to REST polling (G-048).
        if (ev && ev.code !== 1000) {
          onFallbackToPolling?.();
        }
      }
    };
  } catch {
    onFallbackToPolling?.();
    return () => {};
  }
  return () => {
    closedByCaller = true;
    try {
      ws?.close();
    } catch {
      // Ignore close errors during unmount.
    }
  };
}

export function extractApprovalBotId(approval: Approval): string | undefined {
  const detail = approval.detail as Record<string, unknown> | undefined;
  if (detail && typeof detail === 'object') {
    if (typeof detail.bot_id === 'string' && detail.bot_id.trim() !== '') {
      return detail.bot_id.trim();
    }
    if (typeof detail.botId === 'string' && detail.botId.trim() !== '') {
      return detail.botId.trim();
    }
  }
  const rec = approval as unknown as Record<string, unknown>;
  if (typeof rec.bot_id === 'string' && rec.bot_id.trim() !== '') {
    return rec.bot_id.trim();
  }
  if (typeof rec.botId === 'string' && rec.botId.trim() !== '') {
    return rec.botId.trim();
  }
  return undefined;
}

export function RosterRoute({
  subscribeEvents,
  initialBotSignals,
  reducedMotion,
  disableWebSocket = false,
}: RosterRouteProps = {}) {
  const online = useOnlineStatus();
  const navigate = useNavigate();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canReadBots = permissionsLoaded && hasPermission('bot', 'read');
  const canReadChannels = permissionsLoaded && hasPermission('channel', 'read');
  const canReadApprovals = permissionsLoaded && hasPermission('approval', 'read');
  const canReadRuns = permissionsLoaded && hasPermission('run', 'read');
  const canReadEvents = permissionsLoaded && hasPermission('event', 'read');
  const canWriteConversations = permissionsLoaded && hasPermission('conversation', 'write');

  const [pollingFallback, setPollingFallback] = useState(false);
  const runtimeSummary = useRuntimeConnectivity();

  const pollInterval: number | false =
    pollingFallback && canReadEvents && online ? ROSTER_POLLING_FALLBACK_MS : false;

  const botsQuery = useRosterBotsQuery(canReadBots && online, pollInterval);
  const channelsQuery = useRosterChannelsQuery(canReadChannels && online);
  const approvalsQuery = useRosterApprovalsQuery(
    canReadApprovals && online,
    pollInterval,
    canReadRuns,
  );
  const openBotConversation = useOpenBotConversationMutation();

  const [searchText, setSearchText] = useState('');
  const [statusFilter, setStatusFilter] = useState<'all' | AttentionState>('all');
  const [openingBotId, setOpeningBotId] = useState<string | null>(null);
  const [navigationError, setNavigationError] = useState<string | null>(null);
  const [trackersByBot, setTrackersByBot] = useState<
    Readonly<Record<string, AttentionEventTracker>>
  >({});
  const [answeredApprovalIds, setAnsweredApprovalIds] = useState<ReadonlySet<string>>(
    () => new Set(),
  );

  // Subscribe to live HugoEvent stream to fold run/approval/presence updates into per-bot attention rims.
  // Automatically falls back to 15s REST polling (`listBots` + `listApprovals`) when WebSocket fails (G-048).
  useEffect(() => {
    if (!online || !canReadEvents) {
      setEventStreamState('polling');
      return;
    }
    const handleEvent = (event: AttentionStreamEvent) => {
      if (event.type === 'approval.answered') {
        const rawId =
          (typeof event.data?.approval_id === 'string' && event.data.approval_id.trim()) ||
          (typeof event.data?.id === 'string' && event.data.id.trim()) ||
          '';
        if (rawId) {
          setAnsweredApprovalIds((prev) => {
            if (prev.has(rawId)) return prev;
            const next = new Set(prev);
            next.add(rawId);
            return next;
          });
        }
      }

      const botId =
        event.bot_id ??
        (typeof event.data?.bot_id === 'string' ? event.data.bot_id : undefined);
      if (!botId) {
        return;
      }
      setTrackersByBot((prev) => {
        const current = prev[botId] ?? new AttentionEventTracker({ online: true });
        if (event.type === 'bot.presence') {
          const isOnline = event.data?.online !== false;
          return { ...prev, [botId]: current.setOnline(isOnline) };
        }
        if (event.type === 'bot.offline') {
          return { ...prev, [botId]: current.setOnline(false) };
        }
        if (event.type === 'bot.online') {
          return { ...prev, [botId]: current.setOnline(true) };
        }
        return { ...prev, [botId]: current.applyEvent(event) };
      });
    };

    if (subscribeEvents) {
      setEventStreamState('live');
      const unsubscribe = subscribeEvents(handleEvent);
      return () => {
        unsubscribe();
        setEventStreamState('polling');
      };
    }
    if (disableWebSocket) {
      setEventStreamState('polling');
      return;
    }
    const disconnect = connectDefaultEventStream(handleEvent, {
      onConnected: () => setEventStreamState('live'),
      onFallbackToPolling: () => {
        setPollingFallback(true);
        setEventStreamState('polling');
      },
    });
    return () => {
      disconnect();
      setEventStreamState('polling');
    };
  }, [canReadEvents, subscribeEvents, disableWebSocket, online]);

  const bots = useMemo(() => botsQuery.data ?? [], [botsQuery.data]);
  const channels = useMemo(() => channelsQuery.data ?? [], [channelsQuery.data]);

  const seededApprovalsByBot = useMemo(() => {
    const byBot = new Map<string, string[]>();
    for (const approval of approvalsQuery.data ?? []) {
      const botId = extractApprovalBotId(approval);
      const approvalId = typeof approval.id === 'string' ? approval.id.trim() : '';
      if (!botId || !approvalId || answeredApprovalIds.has(approvalId)) {
        continue;
      }
      const list = byBot.get(botId);
      if (list) {
        list.push(approvalId);
      } else {
        byBot.set(botId, [approvalId]);
      }
    }
    return byBot;
  }, [approvalsQuery.data, answeredApprovalIds]);

  const botSnapshots = useMemo(() => {
    const map = new Map<string, AttentionSnapshot>();
    for (const bot of bots) {
      const botId = bot.id ?? '';
      if (!botId) continue;
      const seededIds = seededApprovalsByBot.get(botId) ?? [];
      let tracker = trackersByBot[botId] ?? new AttentionEventTracker({ online: true });
      for (const approvalId of seededIds) {
        tracker = tracker.applyEvent({
          type: 'approval.requested',
          bot_id: botId,
          data: { approval_id: approvalId },
        });
      }
      const injected = initialBotSignals?.[botId];
      const trackerSnap = tracker.toSnapshot();
      const pendingApprovals =
        (injected?.pendingApprovals ?? 0) + trackerSnap.totals.attentionNeeded;
      const failedRuns =
        (injected?.failedRuns ?? 0) + trackerSnap.totals.urgent;
      const activeRuns =
        (injected?.activeRuns ?? 0) + trackerSnap.totals.working;
      const botOnline =
        online &&
        (injected?.online ?? true) &&
        !trackerSnap.isOffline;

      map.set(
        botId,
        computeAttentionState({
          failedRuns,
          urgentAlerts: injected?.urgentAlerts,
          pendingApprovals,
          pendingMfaPrompts: injected?.pendingMfaPrompts,
          pendingSignInRequests: injected?.pendingSignInRequests,
          pendingDiscoveryConsents: injected?.pendingDiscoveryConsents,
          pendingQuestions: injected?.pendingQuestions,
          activeRuns,
          online: botOnline,
          targets:
            injected?.targets ??
            (trackerSnap.primaryTarget ? [trackerSnap.primaryTarget] : undefined),
          maxBadgeCount: injected?.maxBadgeCount,
        }),
      );
    }
    return map;
  }, [bots, trackersByBot, seededApprovalsByBot, initialBotSignals, online]);

  // Keep browser document title synced with aggregate fleet attention state.
  useEffect(() => {
    if (typeof document === 'undefined' || botSnapshots.size === 0) {
      return;
    }
    const previousTitle = document.title;
    const aggregate = mergeAttentionSnapshots(botSnapshots.values());
    document.title = formatAttentionTabTitle(aggregate, 'HUGO');
    return () => {
      document.title = previousTitle;
    };
  }, [botSnapshots]);

  const query = searchText.trim().toLowerCase();

  const filteredBots = useMemo(() => {
    return bots.filter((bot) => {
      const botId = bot.id ?? '';
      const snapshot = botSnapshots.get(botId) ?? computeAttentionState({ online });
      if (statusFilter !== 'all' && snapshot.state !== statusFilter) {
        return false;
      }
      if (!query) return true;
      return (
        (bot.name ?? '').toLowerCase().includes(query) ||
        (bot.instructions ?? '').toLowerCase().includes(query) ||
        (bot.placement ?? '').toLowerCase().includes(query)
      );
    });
  }, [bots, botSnapshots, online, statusFilter, query]);

  const filteredChannels = useMemo(() => {
    if (!query) return channels;
    return channels.filter(
      (channel) =>
        (channel.name ?? '').toLowerCase().includes(query) ||
        (channel.instructions ?? '').toLowerCase().includes(query),
    );
  }, [channels, query]);

  const handleOpenBot = useCallback(
    async (bot: Bot) => {
      const botId = bot.id ?? '';
      if (!botId || openingBotId !== null) {
        return;
      }
      setOpeningBotId(botId);
      setNavigationError(null);
      try {
        const target = await openBotConversation.mutateAsync({
          bot,
          canCreateConversation: canWriteConversations,
        });
        await navigate({ to: target });
      } catch (err: unknown) {
        setNavigationError(
          err instanceof Error ? err.message : 'Unable to open conversation.',
        );
      } finally {
        setOpeningBotId(null);
      }
    },
    [openingBotId, openBotConversation, canWriteConversations, navigate],
  );

  const handleOpenChannel = useCallback(
    (channel: Channel) => {
      const channelId = channel.id ?? '';
      if (!channelId) return;
      void navigate({ to: `/channels/${encodeURIComponent(channelId)}` });
    },
    [navigate],
  );

  const handleRetry = useCallback(() => {
    setNavigationError(null);
    void botsQuery.refetch();
    if (canReadChannels) {
      void channelsQuery.refetch();
    }
  }, [botsQuery, channelsQuery, canReadChannels]);

  const hasData = bots.length > 0 || channels.length > 0;
  const forbiddenBots = permissionsLoaded && !canReadBots;

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online) {
    lifecycle = 'offline';
  } else if (!permissionsLoaded || (canReadBots && botsQuery.isPending)) {
    lifecycle = 'loading';
  } else if (forbiddenBots) {
    lifecycle = 'error';
  } else if (botsQuery.isError) {
    lifecycle = 'error';
  } else if (!hasData) {
    lifecycle = 'empty';
  }

  const rosterBody = (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center gap-3">
        <div className="min-w-60 flex-1">
          <Input
            data-testid="roster-search"
            type="search"
            aria-label="Search bots and channels"
            placeholder="Search bots and channels…"
            value={searchText}
            onChange={(e) => setSearchText(e.target.value)}
          />
        </div>
        <label className="inline-flex items-center gap-2 text-xs">
          <span style={{ color: 'var(--hugo-ink-secondary)' }}>Status</span>
          <select
            data-testid="roster-filter"
            aria-label="Filter bots by status"
            value={statusFilter}
            onChange={(e) =>
              setStatusFilter(e.target.value as 'all' | AttentionState)
            }
            className="hugo-focus-ring border text-sm"
            style={{
              backgroundColor: 'var(--hugo-fill-control)',
              borderColor: 'var(--hugo-fill-border-strong)',
              color: 'var(--hugo-ink-primary)',
              borderRadius: 'var(--hugo-radius-md)',
              paddingInline: '14px',
              paddingBlock: '6px',
            }}
          >
            <option value="all">All statuses</option>
            <option value="urgent">Urgent</option>
            <option value="attention_needed">Needs input</option>
            <option value="working">Working</option>
            <option value="idle">Ready</option>
            <option value="offline">Offline</option>
          </select>
        </label>
        <span
          className="text-xs font-mono"
          style={{ color: 'var(--hugo-ink-muted)' }}
        >
          {filteredBots.length} bot{filteredBots.length === 1 ? '' : 's'} ·{' '}
          {filteredChannels.length} channel{filteredChannels.length === 1 ? '' : 's'}
        </span>
      </div>

      {navigationError && (
        <div
          data-testid="roster-nav-error"
          role="alert"
          className="border px-3 py-2 text-xs"
          style={{
            backgroundColor: 'var(--hugo-status-error-surface)',
            borderColor: 'var(--hugo-status-error)',
            color: 'var(--hugo-status-error)',
            borderRadius: 'var(--hugo-radius-sm)',
          }}
        >
          {navigationError}
        </div>
      )}

      <div className="space-y-2.5" data-testid="roster-bots-section">
        <h2
          className="m-0 text-xs font-semibold uppercase tracking-wide"
          style={{ color: 'var(--hugo-ink-muted)' }}
        >
          Bots
        </h2>

        {filteredBots.length === 0 ? (
          <Card data-testid="roster-bots-empty">
            <CardContent>
              <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                {query
                  ? `No bots match "${searchText.trim()}".`
                  : 'No bots in this workspace yet.'}
              </p>
            </CardContent>
          </Card>
        ) : (
          <div className="space-y-2">
            {filteredBots.map((bot, idx) => {
              const botId = bot.id ?? `bot-${idx}`;
              const botName = bot.name ?? botId;
              const snapshot =
                botSnapshots.get(botId) ?? computeAttentionState({ online });
              const identity = pickBotIdentity(bot);
              const accent = getBotAccentVar(identity);
              const placementText = bot.placement === 'cloud' ? 'Cloud' : 'Local';
              const summary =
                bot.instructions?.split('\n')[0]?.trim() ||
                `${placementText} assistant`;
              const isBusy = openingBotId === botId;

              const rowStyle = {
                '--hugo-bot-accent': accent,
                backgroundColor: 'var(--hugo-surface-card)',
                borderColor: 'var(--hugo-fill-border)',
                borderRadius: 'var(--hugo-radius-md)',
                color: 'var(--hugo-ink-primary)',
                minHeight: 'var(--hugo-control-height-lg)',
              } as CSSProperties;

              return (
                <button
                  key={botId}
                  type="button"
                  data-testid="roster-row"
                  data-bot-id={botId}
                  data-attention-state={snapshot.state}
                  disabled={openingBotId !== null}
                  onClick={() => void handleOpenBot(bot)}
                  className="hugo-focus-ring hugo-transition flex w-full cursor-pointer items-center justify-between gap-3 border px-3 py-2.5 text-left disabled:opacity-60"
                  style={rowStyle}
                >
                  <div className="flex min-w-0 items-center gap-3">
                    <HugoAttentionRim
                      snapshot={snapshot}
                      size={36}
                      showLabel={false}
                      reducedMotion={reducedMotion}
                      testId={`attention-rim-${botId}`}
                    >
                      <span
                        aria-hidden="true"
                        className="inline-flex h-6 w-6 items-center justify-center rounded-full text-xs font-semibold"
                        style={{
                          backgroundColor: accent,
                          color: 'var(--hugo-ink-inverse)',
                        }}
                      >
                        {botName.slice(0, 1).toUpperCase()}
                      </span>
                    </HugoAttentionRim>
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <span className="truncate font-medium">{botName}</span>
                        {isBusy && (
                          <span
                            className="text-xs"
                            style={{ color: 'var(--hugo-ink-muted)' }}
                          >
                            Opening…
                          </span>
                        )}
                      </div>
                      <div
                        className="truncate text-xs"
                        style={{ color: 'var(--hugo-ink-secondary)' }}
                      >
                        {summary}
                      </div>
                    </div>
                  </div>

                  <div className="flex shrink-0 items-center gap-2">
                    <span
                      className="font-mono text-xs"
                      style={{
                        backgroundColor: 'var(--hugo-fill-muted)',
                        color: 'var(--hugo-ink-secondary)',
                        borderRadius: 'var(--hugo-radius-pill)',
                        paddingInline: '12px',
                        paddingBlock: '3px',
                      }}
                    >
                      {placementText}
                    </span>
                    <StatusPill
                      tone={statusToneForAttention(snapshot.state)}
                      label={snapshot.accessibleLabel}
                    />
                  </div>
                </button>
              );
            })}
          </div>
        )}
      </div>

      {canReadChannels && (
        <div className="space-y-2.5" data-testid="roster-channels-section">
          <h2
            className="m-0 text-xs font-semibold uppercase tracking-wide"
            style={{ color: 'var(--hugo-ink-muted)' }}
          >
            Channels
          </h2>

          {filteredChannels.length === 0 ? (
            <Card data-testid="roster-channels-empty">
              <CardContent>
                <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  {query
                    ? `No channels match "${searchText.trim()}".`
                    : 'No channels configured yet.'}
                </p>
              </CardContent>
            </Card>
          ) : (
            <div className="space-y-2">
              {filteredChannels.map((channel) => (
                <button
                  key={channel.id}
                  type="button"
                  data-testid="roster-channel"
                  data-channel-id={channel.id}
                  onClick={() => handleOpenChannel(channel)}
                  className="hugo-focus-ring hugo-transition flex w-full cursor-pointer items-center justify-between gap-3 border px-3 py-2.5 text-left"
                  style={{
                    backgroundColor: 'var(--hugo-surface-card)',
                    borderColor: 'var(--hugo-fill-border)',
                    borderRadius: 'var(--hugo-radius-md)',
                    color: 'var(--hugo-ink-primary)',
                    minHeight: 'var(--hugo-control-height-lg)',
                  }}
                >
                  <div className="min-w-0">
                    <div className="truncate font-medium">#{channel.name}</div>
                    {channel.instructions && (
                      <div
                        className="truncate text-xs"
                        style={{ color: 'var(--hugo-ink-secondary)' }}
                      >
                        {channel.instructions}
                      </div>
                    )}
                  </div>
                  <div className="flex shrink-0 items-center gap-2">
                    <StatusPill tone="info" label={routingLabel(channel.routing)} />
                  </div>
                </button>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );

  return (
    <section data-testid="screen-roster" className="mx-auto w-full max-w-5xl space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Roster</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Bots, channels, and live workspace presence.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            data-testid="roster-status-pill"
            tone={
              !online
                ? 'warn'
                : forbiddenBots || botsQuery.isError
                  ? 'error'
                  : !permissionsLoaded ||
                      (canReadBots && botsQuery.isPending) ||
                      runtimeSummary.isLoading
                    ? 'info'
                    : runtimeSummary.connectedBotServers > 0
                      ? 'ok'
                      : runtimeSummary.isError
                        ? 'error'
                        : 'warn'
            }
            label={
              !online
                ? 'Offline'
                : !permissionsLoaded || (canReadBots && botsQuery.isPending)
                  ? 'Loading'
                  : forbiddenBots
                    ? 'Forbidden'
                    : botsQuery.isError
                      ? 'Error'
                      : runtimeSummary.isLoading
                        ? 'Checking Bot Servers…'
                        : runtimeSummary.connectedBotServers > 0
                          ? 'Bot Server Online'
                          : runtimeSummary.isError
                            ? 'Status Unavailable'
                            : 'No Bot Server'
            }
          />
          <PermissionGate require={{ obj: 'bot', act: 'write' }}>
            {runtimeSummary.connectedBotServers > 0 ? (
              <Link
                to="/bots/new"
                data-testid="roster-new-bot"
                className="hugo-focus-ring hugo-transition inline-flex items-center border text-sm font-medium"
                style={{
                  borderColor: 'var(--hugo-identity-teal)',
                  backgroundColor: 'var(--hugo-identity-teal)',
                  color: 'var(--hugo-ink-inverse)',
                  borderRadius: 'var(--hugo-radius-md)',
                  paddingInline: '16px',
                  paddingBlock: '6px',
                }}
              >
                New bot
              </Link>
            ) : runtimeSummary.isLoading ? (
              <div className="inline-flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  disabled
                  aria-disabled="true"
                  data-runtime-loading="true"
                  data-testid="roster-new-bot"
                  className="inline-flex cursor-wait items-center border text-sm font-medium opacity-60"
                  style={{
                    borderColor: 'var(--hugo-fill-border-strong)',
                    backgroundColor: 'var(--hugo-fill-muted)',
                    color: 'var(--hugo-ink-muted)',
                    borderRadius: 'var(--hugo-radius-md)',
                    paddingInline: '16px',
                    paddingBlock: '6px',
                  }}
                >
                  New bot
                </button>
              </div>
            ) : (
              <div className="inline-flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  disabled
                  aria-disabled="true"
                  aria-describedby="roster-new-bot-gate-reason"
                  data-testid="roster-new-bot"
                  title={
                    runtimeSummary.isError
                      ? 'Unable to verify Bot Server connectivity — refresh to retry'
                      : 'Connect a Bot Server first to create a new bot'
                  }
                  className="inline-flex cursor-not-allowed items-center border text-sm font-medium opacity-50"
                  style={{
                    borderColor: 'var(--hugo-fill-border-strong)',
                    backgroundColor: 'var(--hugo-fill-muted)',
                    color: 'var(--hugo-ink-muted)',
                    borderRadius: 'var(--hugo-radius-md)',
                    paddingInline: '16px',
                    paddingBlock: '6px',
                  }}
                >
                  New bot
                </button>
                <span
                  id="roster-new-bot-gate-reason"
                  data-testid="roster-new-bot-gate-reason"
                  className="text-xs"
                  style={{
                    color: runtimeSummary.isError
                      ? 'var(--hugo-status-error)'
                      : 'var(--hugo-status-warn)',
                  }}
                >
                  {runtimeSummary.isError
                    ? 'Unable to verify Bot Server connectivity — refresh to retry'
                    : 'Connect a Bot Server first to create a new bot'}
                </span>
              </div>
            )}
          </PermissionGate>
        </div>
      </header>

      {forbiddenBots ? (
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view bots in this workspace."
          />
        </div>
      ) : (
        <ScreenState
          state={lifecycle}
          emptyTitle="No bots in this workspace yet"
          emptyDescription="Create your first bot to start delegating tasks."
          errorMessage={
            botsQuery.error instanceof Error
              ? botsQuery.error.message
              : 'Unable to load roster.'
          }
          onRetry={handleRetry}
          retryTestId="roster-error-retry"
        >
          {hasData ? rosterBody : null}
        </ScreenState>
      )}
    </section>
  );
}
