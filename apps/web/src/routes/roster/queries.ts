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
  return Array.isArray(data.items) ? data.items : [];
}

export function useRosterBotsQuery(enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: ROSTER_BOTS_QUERY_KEY,
    queryFn: ({ signal }) => fetchBots(api, signal),
    enabled,
    staleTime: 10_000,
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

export function useRosterApprovalsQuery(enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: ROSTER_APPROVALS_QUERY_KEY,
    queryFn: ({ signal }) => fetchPendingApprovals(api, signal),
    enabled,
    staleTime: 10_000,
  });
}

/**
 * Resolves the bot's latest direct conversation, creating a fresh one when
 * none exists and the caller holds `conversation:write`.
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
  const { data, response } = await api.GET('/api/v1/bots/{botId}/conversations', {
    params: { path: { botId }, query: { limit: 10 } },
  });

  if (response.ok && data && Array.isArray(data.items) && data.items.length > 0) {
    const first = data.items[0];
    if (first?.id) {
      return `/bots/${encodeURIComponent(botId)}/c/${encodeURIComponent(first.id)}`;
    }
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
