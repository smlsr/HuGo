import { useMutation, useQuery } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient, type ApiClient } from '../../app/api';

export type Bot = components['schemas']['Bot'];
export type Channel = components['schemas']['Channel'];
export type Conversation = components['schemas']['Conversation'];
export type Approval = components['schemas']['Approval'];

export const ROSTER_BOTS_QUERY_KEY = ['roster', 'bots'] as const;
export const ROSTER_CHANNELS_QUERY_KEY = ['roster', 'channels'] as const;
export const ROSTER_APPROVALS_QUERY_KEY = ['roster', 'approvals'] as const;

export async function fetchBots(api: ApiClient, signal?: AbortSignal): Promise<Bot[]> {
  const { data, response } = await api.GET('/api/v1/bots', { signal });
  if (!response.ok || !data) {
    throw new Error(`Unable to load bots (HTTP ${response.status}).`);
  }
  return Array.isArray(data.items) ? data.items : [];
}

export async function fetchChannels(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<Channel[]> {
  const { data, response } = await api.GET('/api/v1/channels', { signal });
  if (response.status === 403 || response.status === 404) {
    return [];
  }
  if (!response.ok || !data) {
    throw new Error(`Unable to load channels (HTTP ${response.status}).`);
  }
  return Array.isArray(data.items) ? data.items : [];
}

export async function fetchPendingApprovals(
  api: ApiClient,
  signal?: AbortSignal,
  canReadRuns = false,
): Promise<Approval[]> {
  const { data, response } = await api.GET('/api/v1/approvals', {
    params: { query: { status: 'open' } },
    signal,
  });
  if (response.status === 403 || response.status === 404) {
    return [];
  }
  if (!response.ok || !data) {
    return [];
  }
  const items = Array.isArray(data.items) ? data.items : [];
  // Resolve bot_id via getRun(run_id) when an approval lacks detail.bot_id and the
  // caller holds `run:read` (approver personas hold approval:read without run:read).
  const runBotCache = new Map<string, string | undefined>();
  const enriched: Approval[] = [];
  for (const item of items) {
    const detail = (item.detail ?? {}) as Record<string, unknown>;
    const hasBotId =
      (typeof detail.bot_id === 'string' && detail.bot_id.trim() !== '') ||
      (typeof detail.botId === 'string' && detail.botId.trim() !== '');
    if (canReadRuns && !hasBotId && typeof item.run_id === 'string' && item.run_id.trim() !== '') {
      const runId = item.run_id.trim();
      let resolvedBotId = runBotCache.get(runId);
      if (!runBotCache.has(runId)) {
        try {
          const runRes = await api.GET('/api/v1/runs/{runId}', {
            params: { path: { runId } },
            signal,
          });
          resolvedBotId =
            runRes.response.ok && typeof runRes.data?.bot_id === 'string'
              ? runRes.data.bot_id
              : undefined;
        } catch {
          resolvedBotId = undefined;
        }
        runBotCache.set(runId, resolvedBotId);
      }
      if (resolvedBotId) {
        enriched.push({
          ...item,
          detail: { ...detail, bot_id: resolvedBotId },
        });
        continue;
      }
    }
    enriched.push(item);
  }
  return enriched;
}

export function useRosterBotsQuery(
  enabled = true,
  refetchInterval: number | false = false,
) {
  const api = useApiClient();
  return useQuery({
    queryKey: ROSTER_BOTS_QUERY_KEY,
    queryFn: ({ signal }) => fetchBots(api, signal),
    enabled,
    staleTime: 10_000,
    refetchInterval,
  });
}

export function useRosterChannelsQuery(enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: ROSTER_CHANNELS_QUERY_KEY,
    queryFn: ({ signal }) => fetchChannels(api, signal),
    enabled,
    staleTime: 10_000,
  });
}

export function useRosterApprovalsQuery(
  enabled = true,
  refetchInterval: number | false = false,
  canReadRuns = false,
) {
  const api = useApiClient();
  return useQuery({
    queryKey: [...ROSTER_APPROVALS_QUERY_KEY, canReadRuns ? 'with-runs' : 'no-runs'] as const,
    queryFn: ({ signal }) => fetchPendingApprovals(api, signal, canReadRuns),
    enabled,
    staleTime: 10_000,
    refetchInterval,
  });
}

/**
 * Resolves the bot's newest direct conversation, creating a fresh one when
 * none exists and the caller holds `conversation:write`.
 *
 * `GET /api/v1/bots/{botId}/conversations` returns items ordered ascending by ULID
 * with cursor pagination (max `limit=200`, no `kind` filter), so we drain `next_cursor`
 * pages, filter `kind === 'direct'`, and pick the last direct conversation.
 */
export async function resolveBotConversationTarget(
  api: ApiClient,
  bot: Bot,
  canCreateConversation: boolean,
): Promise<string> {
  const botId = bot.id ?? '';
  if (!botId) {
    return '/';
  }
  const botName = bot.name ?? botId;
  let newestDirectId: string | undefined;
  let cursor: string | undefined;
  const seenCursors = new Set<string>();
  const MAX_PAGES = 50;

  for (let page = 0; page < MAX_PAGES; page += 1) {
    const { data, response } = await api.GET('/api/v1/bots/{botId}/conversations', {
      params: {
        path: { botId },
        query: {
          limit: 200,
          ...(cursor ? { cursor } : {}),
        },
      },
    });
    if (!response.ok || !data || !Array.isArray(data.items)) {
      break;
    }
    for (const conv of data.items) {
      if (
        conv &&
        typeof conv.id === 'string' &&
        conv.id !== '' &&
        (conv.kind ?? 'direct') === 'direct'
      ) {
        newestDirectId = conv.id;
      }
    }
    const nextCursor =
      typeof data.next_cursor === 'string' && data.next_cursor.trim() !== ''
        ? data.next_cursor.trim()
        : undefined;
    if (!nextCursor || seenCursors.has(nextCursor)) {
      break;
    }
    seenCursors.add(nextCursor);
    cursor = nextCursor;
  }

  if (newestDirectId) {
    return `/bots/${encodeURIComponent(botId)}/c/${encodeURIComponent(newestDirectId)}`;
  }

  if (canCreateConversation) {
    const created = await api.POST('/api/v1/bots/{botId}/conversations', {
      params: { path: { botId } },
      body: { kind: 'direct', title: `Chat with ${botName}` },
      headers: { 'Idempotency-Key': createIdempotencyKey('conv-create') },
    });
    if (created.response.ok && created.data?.id) {
      return `/bots/${encodeURIComponent(botId)}/c/${encodeURIComponent(created.data.id)}`;
    }
  }

  return `/bots/${encodeURIComponent(botId)}/panel`;
}

export function useOpenBotConversationMutation() {
  const api = useApiClient();
  return useMutation({
    mutationFn: ({
      bot,
      canCreateConversation,
    }: {
      bot: Bot;
      canCreateConversation: boolean;
    }) => resolveBotConversationTarget(api, bot, canCreateConversation),
  });
}
