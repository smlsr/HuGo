import { useMutation, useQuery } from '@tanstack/react-query';
import type { components, operations } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient, type ApiClient } from '../../app/api';

export type Bot = components['schemas']['Bot'];
export type CreateBotRequest =
  operations['createBot']['requestBody']['content']['application/json'];
export type RegistryPluginSummary = NonNullable<
  operations['searchRegistry']['responses'][200]['content']['application/json']['items']
>[number];
export type Problem = components['schemas']['Problem'];

export const CREATE_BOT_TEMPLATES_QUERY_KEY = ['create-bot', 'templates'] as const;

export interface PlanLimitError extends Error {
  planLimit: true;
  detail?: string;
}

export function isPlanLimitError(err: unknown): err is PlanLimitError {
  return Boolean(err && typeof err === 'object' && (err as { planLimit?: boolean }).planLimit);
}

export async function fetchBotTemplates(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<RegistryPluginSummary[]> {
  const { data, response } = await api.GET('/api/v1/registry/plugins', {
    params: { query: { q: 'template', limit: 20 } },
    signal,
  });
  if (response.status === 403 || response.status === 404) {
    return [];
  }
  if (!response.ok || !data) {
    throw new Error(`Unable to load starter templates (HTTP ${response.status}).`);
  }
  return Array.isArray(data.items) ? data.items : [];
}

export function useBotTemplatesQuery(enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: CREATE_BOT_TEMPLATES_QUERY_KEY,
    queryFn: ({ signal }) => fetchBotTemplates(api, signal),
    enabled,
    staleTime: 60_000,
  });
}

function makePlanLimitError(problem?: unknown): PlanLimitError {
  const rec = (problem ?? {}) as Record<string, unknown>;
  const detail =
    typeof rec.detail === 'string' && rec.detail.trim() !== ''
      ? rec.detail
      : 'Your current workspace plan has reached its bot limit. Upgrade your plan to add another bot.';
  const err = new Error(detail) as PlanLimitError;
  err.planLimit = true;
  err.detail = detail;
  return err;
}

export function useCreateBotMutation() {
  const api = useApiClient();
  return useMutation({
    mutationFn: async (body: CreateBotRequest): Promise<Bot> => {
      const { data, error, response } = await api.POST('/api/v1/bots', {
        body,
        headers: {
          'Idempotency-Key': createIdempotencyKey('bot-create'),
        },
      });
      if (response.status === 402) {
        throw makePlanLimitError(error);
      }
      if (!response.ok || !data) {
        throw new Error(
          response.status === 403
            ? 'You do not have permission to create bots.'
            : `Unable to create bot (HTTP ${response.status}).`,
        );
      }
      return data;
    },
  });
}

export function useImportBotMutation() {
  const api = useApiClient();
  return useMutation({
    mutationFn: async (bundle: Record<string, unknown>): Promise<Bot> => {
      const { data, error, response } = await api.POST('/api/v1/bots/import', {
        body: bundle,
        headers: {
          'Idempotency-Key': createIdempotencyKey('bot-import'),
        },
      });
      if (response.status === 402) {
        throw makePlanLimitError(error);
      }
      if (!response.ok || !data) {
        throw new Error(
          response.status === 422
            ? 'The selected file is not a valid HUGO bot bundle.'
            : `Unable to import bot (HTTP ${response.status}).`,
        );
      }
      return data;
    },
  });
}

/**
 * Resolves the post-create destination: starts a direct conversation if permitted,
 * falling back to the bot panel when the caller cannot create conversations.
 */
export async function resolveCreatedBotDestination(
  api: ApiClient,
  bot: Bot,
  canCreateConversation: boolean,
): Promise<string> {
  const botId = bot.id ?? '';
  if (!botId) {
    return '/';
  }
  const botName = bot.name ?? botId;
  if (canCreateConversation) {
    const res = await api.POST('/api/v1/bots/{botId}/conversations', {
      params: { path: { botId } },
      body: { kind: 'direct', title: `Getting started with ${botName}` },
      headers: { 'Idempotency-Key': createIdempotencyKey('newbot-conv') },
    });
    if (res.response.ok && res.data?.id) {
      return `/bots/${encodeURIComponent(botId)}/c/${encodeURIComponent(res.data.id)}`;
    }
  }
  return `/bots/${encodeURIComponent(botId)}/panel`;
}
