import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';

export type Bot = components['schemas']['Bot'];
export type Channel = components['schemas']['Channel'];
export type ChannelMember = components['schemas']['ChannelMember'];
export type Conversation = components['schemas']['Conversation'];

export interface ChannelApiError extends Error {
  status?: number;
  code?: string;
  offline?: boolean;
}

export function createChannelApiError(
  error: unknown,
  status: number | undefined,
  fallbackMessage: string,
): ChannelApiError {
  const errRecord =
    error !== null && typeof error === 'object' && !Array.isArray(error)
      ? (error as Record<string, unknown>)
      : null;

  const detail =
    typeof errRecord?.detail === 'string' && errRecord.detail.trim() !== ''
      ? errRecord.detail.trim()
      : typeof errRecord?.title === 'string' && errRecord.title.trim() !== ''
        ? errRecord.title.trim()
        : fallbackMessage;

  const code =
    typeof errRecord?.code === 'string' && errRecord.code.trim() !== ''
      ? errRecord.code.trim()
      : undefined;

  const err = new Error(detail) as ChannelApiError;
  err.status = status;
  err.code = code;
  err.offline = status === 503 && code === 'bot_offline';
  return err;
}

export function isChannelOfflineError(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false;
  const rec = error as { offline?: boolean; status?: number; code?: string; name?: string };
  if (rec.offline === true) return true;
  if (rec.status === 503 && rec.code === 'bot_offline') return true;
  if (rec.name === 'TypeError' && typeof navigator !== 'undefined' && !navigator.onLine) {
    return true;
  }
  return false;
}

export const channelQueryKeys = {
  bots: ['channels', 'bots'] as const,
  list: ['channels', 'list'] as const,
  detail: (channelId: string) => ['channels', 'detail', channelId] as const,
  messages: (conversationId: string) => ['channels', 'messages', conversationId] as const,
};

export function useChannelBotsQuery() {
  const api = useApiClient();
  return useQuery({
    queryKey: channelQueryKeys.bots,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/bots', { signal });
      if (!response.ok || !data) {
        throw createChannelApiError(
          error,
          response.status,
          `Unable to load bots (HTTP ${response.status}).`,
        );
      }
      return data.items;
    },
  });
}

export function useChannelsQuery() {
  const api = useApiClient();
  return useQuery({
    queryKey: channelQueryKeys.list,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/channels', { signal });
      if (!response.ok || !data) {
        throw createChannelApiError(
          error,
          response.status,
          `Unable to load channels (HTTP ${response.status}).`,
        );
      }
      return data.items;
    },
  });
}

export function useChannelQuery(channelId: string | undefined) {
  const api = useApiClient();
  return useQuery({
    queryKey: channelQueryKeys.detail(channelId ?? ''),
    enabled: Boolean(channelId),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/channels/{channelId}', {
        params: { path: { channelId: channelId! } },
        signal,
      });
      if (!response.ok || !data) {
        throw createChannelApiError(
          error,
          response.status,
          `Unable to load channel (HTTP ${response.status}).`,
        );
      }
      return data;
    },
  });
}

export function useChannelMessagesQuery(conversationId: string | undefined) {
  const api = useApiClient();
  return useQuery({
    queryKey: channelQueryKeys.messages(conversationId ?? ''),
    enabled: Boolean(conversationId),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET(
        '/api/v1/conversations/{conversationId}/messages',
        {
          params: { path: { conversationId: conversationId! } },
          signal,
        },
      );
      if (response.status === 404) {
        return [] as Conversation[];
      }
      if (!response.ok || !data) {
        throw createChannelApiError(
          error,
          response.status,
          `Unable to load channel messages (HTTP ${response.status}).`,
        );
      }
      return data.items;
    },
  });
}

export function useCreateChannelMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: Record<string, unknown>) => {
      const { data, error, response } = await api.POST('/api/v1/channels', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('channel-create') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createChannelApiError(
          error,
          response.status,
          `Unable to create channel (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: channelQueryKeys.list });
    },
  });
}

export function useUpdateChannelMutation(channelId: string | undefined) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: Record<string, unknown>) => {
      if (!channelId) {
        throw createChannelApiError(null, 400, 'No channel selected.');
      }
      const { data, error, response } = await api.PATCH('/api/v1/channels/{channelId}', {
        params: {
          path: { channelId },
          header: { 'Idempotency-Key': createIdempotencyKey('channel-update') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createChannelApiError(
          error,
          response.status,
          `Unable to update channel routing (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: channelQueryKeys.list });
      if (channelId) {
        await queryClient.invalidateQueries({ queryKey: channelQueryKeys.detail(channelId) });
      }
    },
  });
}

export interface PutChannelMembersInput {
  members: ChannelMember[];
  lead_bot_id?: string | null;
  version?: number;
}

export function usePutChannelMembersMutation(channelId: string | undefined) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (input: PutChannelMembersInput) => {
      if (!channelId) {
        throw createChannelApiError(null, 400, 'No channel selected.');
      }
      const { data, error, response } = await api.PUT('/api/v1/channels/{channelId}/members', {
        params: {
          path: { channelId },
          header: { 'Idempotency-Key': createIdempotencyKey('channel-members') },
        },
        body: {
          members: input.members,
          ...(input.lead_bot_id !== undefined ? { lead_bot_id: input.lead_bot_id } : {}),
          ...(input.version !== undefined ? { version: input.version } : {}),
        },
      });
      if (!response.ok || !data) {
        throw createChannelApiError(
          error,
          response.status,
          `Unable to save channel members (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: channelQueryKeys.list });
      if (channelId) {
        await queryClient.invalidateQueries({ queryKey: channelQueryKeys.detail(channelId) });
      }
    },
  });
}

export function useSendChannelMessageMutation(channelId: string | undefined) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (text: string) => {
      if (!channelId) {
        throw createChannelApiError(null, 400, 'No channel selected.');
      }
      const { data, error, response } = await api.POST('/api/v1/channels/{channelId}/messages', {
        params: {
          path: { channelId },
          header: { 'Idempotency-Key': createIdempotencyKey('channel-send') },
        },
        body: { text },
      });
      if (!response.ok || !data) {
        throw createChannelApiError(
          error,
          response.status,
          `Unable to send channel message (HTTP ${response.status}).`,
        );
      }
      return {
        channel: data,
        queued: response.status === 202 || data.queued === true,
      };
    },
    onSuccess: async (res) => {
      if (res.channel.conversation_id) {
        await queryClient.invalidateQueries({
          queryKey: channelQueryKeys.messages(res.channel.conversation_id),
        });
      }
      if (channelId) {
        await queryClient.invalidateQueries({ queryKey: channelQueryKeys.detail(channelId) });
      }
    },
  });
}
