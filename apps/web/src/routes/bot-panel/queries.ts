import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components, operations } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient, type ApiClient } from '../../app/api';

export type Bot = components['schemas']['Bot'];
export type UpdateBotBody =
  operations['updateBot']['requestBody']['content']['application/json'];
export type ModelSelection = components['schemas']['ModelSelection'];
export type InferenceModel = components['schemas']['InferenceModel'];
export type Computer = components['schemas']['Computer'];

export const botPanelBotQueryKey = (botId: string) => ['bot-panel', 'bot', botId] as const;
export const botPanelGrantsQueryKey = (botId: string) =>
  ['bot-panel', 'grants', botId] as const;
export const botPanelModelsQueryKey = ['bot-panel', 'inference-models'] as const;
export const botPanelComputersQueryKey = ['bot-panel', 'computers'] as const;

export interface BotGrantItem {
  kind: string;
  ref: string;
}

export interface BotNotFoundError extends Error {
  notFound: true;
}

export function isNotFoundError(err: unknown): err is BotNotFoundError {
  return Boolean(err && typeof err === 'object' && (err as { notFound?: boolean }).notFound);
}

export async function fetchBotDetail(
  api: ApiClient,
  botId: string,
  signal?: AbortSignal,
): Promise<Bot> {
  const { data, response } = await api.GET('/api/v1/bots/{botId}', {
    params: { path: { botId } },
    signal,
  });
  if (response.status === 404) {
    const err = new Error('Bot not found.') as BotNotFoundError;
    err.notFound = true;
    throw err;
  }
  if (!response.ok || !data) {
    throw new Error(`Unable to load bot settings (HTTP ${response.status}).`);
  }
  return data;
}

export async function fetchBotGrants(
  api: ApiClient,
  botId: string,
  signal?: AbortSignal,
): Promise<BotGrantItem[]> {
  const { data, response } = await api.GET('/api/v1/bots/{botId}/grants', {
    params: { path: { botId } },
    signal,
  });
  if (!response.ok || !data) {
    return [];
  }
  const rec = data as unknown as Record<string, unknown>;
  const raw = Array.isArray(rec.grants)
    ? rec.grants
    : Array.isArray(rec.items)
      ? rec.items
      : [];
  const parsed: BotGrantItem[] = [];
  for (const entry of raw) {
    if (!entry || typeof entry !== 'object') continue;
    const item = entry as Record<string, unknown>;
    if (typeof item.kind === 'string' && typeof item.ref === 'string') {
      parsed.push({ kind: item.kind, ref: item.ref });
    }
  }
  return parsed;
}

export async function fetchBotPanelModels(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<InferenceModel[]> {
  const { data, response } = await api.GET('/api/v1/inference/models', { signal });
  if (!response.ok || !data) {
    return [];
  }
  return Array.isArray(data.items) ? data.items : [];
}

export async function fetchBotPanelComputers(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<Computer[]> {
  const { data, response } = await api.GET('/api/v1/computers', { signal });
  if (!response.ok || !data) {
    return [];
  }
  return Array.isArray(data.items) ? data.items : [];
}

export function useBotDetailQuery(botId: string, enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: botPanelBotQueryKey(botId),
    queryFn: ({ signal }) => fetchBotDetail(api, botId, signal),
    enabled: enabled && botId !== '',
    staleTime: 10_000,
  });
}

export function useBotGrantsQuery(botId: string, enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: botPanelGrantsQueryKey(botId),
    queryFn: ({ signal }) => fetchBotGrants(api, botId, signal),
    enabled: enabled && botId !== '',
    staleTime: 10_000,
  });
}

export function useBotPanelModelsQuery(enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: botPanelModelsQueryKey,
    queryFn: ({ signal }) => fetchBotPanelModels(api, signal),
    enabled,
    staleTime: 60_000,
  });
}

export function useBotPanelComputersQuery(enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: botPanelComputersQueryKey,
    queryFn: ({ signal }) => fetchBotPanelComputers(api, signal),
    enabled,
    staleTime: 30_000,
  });
}

export function usePutInstructionsMutation(botId: string) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      instructions,
      baseVersion,
    }: {
      instructions: string;
      baseVersion?: number;
    }): Promise<Bot> => {
      const { data, response } = await api.PUT('/api/v1/bots/{botId}/instructions', {
        params: { path: { botId } },
        body: {
          instructions,
          ...(baseVersion !== undefined ? { base_version: baseVersion } : {}),
        },
        headers: {
          'Idempotency-Key': createIdempotencyKey('bot-instr'),
        },
      });
      if (response.status === 409) {
        throw new Error(
          'Instructions changed in another session. Refresh to load the latest version.',
        );
      }
      if (!response.ok || !data) {
        throw new Error(`Unable to save instructions (HTTP ${response.status}).`);
      }
      return data;
    },
    onSuccess: (updated) => {
      queryClient.setQueryData(botPanelBotQueryKey(botId), updated);
    },
  });
}

export function useUpdateBotMutation(botId: string) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (patch: UpdateBotBody): Promise<Bot> => {
      const { data, response } = await api.PATCH('/api/v1/bots/{botId}', {
        params: { path: { botId } },
        body: patch,
        headers: {
          'Idempotency-Key': createIdempotencyKey('bot-patch'),
        },
      });
      if (response.status === 409) {
        throw new Error(
          'Bot settings changed in another session. Refresh before saving again.',
        );
      }
      if (!response.ok || !data) {
        throw new Error(`Unable to update bot settings (HTTP ${response.status}).`);
      }
      return data;
    },
    onSuccess: (updated) => {
      queryClient.setQueryData(botPanelBotQueryKey(botId), updated);
    },
  });
}

export function usePutGrantsMutation(botId: string) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (grants: BotGrantItem[]): Promise<BotGrantItem[]> => {
      const { response } = await api.PUT('/api/v1/bots/{botId}/grants', {
        params: { path: { botId } },
        body: { grants },
        headers: {
          'Idempotency-Key': createIdempotencyKey('bot-grants'),
        },
      });
      if (!response.ok) {
        throw new Error(`Unable to save capability grants (HTTP ${response.status}).`);
      }
      return grants;
    },
    onSuccess: (saved) => {
      queryClient.setQueryData(botPanelGrantsQueryKey(botId), saved);
    },
  });
}

export function useSetPlacementMutation(botId: string) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      placement,
      computerId,
    }: {
      placement: string;
      computerId?: string | null;
    }): Promise<Bot> => {
      const { data, response } = await api.PUT('/api/v1/bots/{botId}/placement', {
        params: { path: { botId } },
        body: {
          placement,
          ...(computerId !== undefined ? { computer_id: computerId } : {}),
        },
        headers: {
          'Idempotency-Key': createIdempotencyKey('bot-placement'),
        },
      });
      if (!response.ok || !data) {
        throw new Error(`Unable to save placement (HTTP ${response.status}).`);
      }
      return data;
    },
    onSuccess: (updated) => {
      queryClient.setQueryData(botPanelBotQueryKey(botId), updated);
    },
  });
}

export function useExportBotMutation(botId: string) {
  const api = useApiClient();
  return useMutation({
    mutationFn: async (): Promise<Record<string, unknown>> => {
      const { data, response } = await api.POST('/api/v1/bots/{botId}/export', {
        params: { path: { botId } },
        body: {},
        headers: {
          'Idempotency-Key': createIdempotencyKey('bot-export'),
        },
      });
      if (!response.ok || !data) {
        throw new Error(`Unable to export bot definition (HTTP ${response.status}).`);
      }
      return data as Record<string, unknown>;
    },
  });
}
