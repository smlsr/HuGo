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
export const botPanelModelProfilesQueryKey = (botId: string) =>
  ['bot-panel', 'model-profiles', botId] as const;
export const botPanelComputersQueryKey = ['bot-panel', 'computers'] as const;

export interface BotPanelModelProfile {
  id: string;
  name: string;
  description?: string;
  scope?: string;
  owner_user_id?: string;
  bot_id?: string;
  deleted_at?: string;
}

export function isBotPanelModelProfileSelectable(
  profile: Pick<BotPanelModelProfile, 'scope' | 'owner_user_id' | 'bot_id' | 'deleted_at'>,
  ctx: { currentUserId?: string; botId?: string },
): boolean {
  if (profile.deleted_at) {
    return false;
  }
  const scope = profile.scope?.trim();
  if (!scope || scope === 'account') {
    return true;
  }
  if (scope === 'user') {
    const owner = profile.owner_user_id?.trim() ?? '';
    const actor = ctx.currentUserId?.trim() ?? '';
    return owner !== '' && actor !== '' && owner === actor;
  }
  if (scope === 'bot') {
    const boundBot = profile.bot_id?.trim() ?? '';
    const currentBot = ctx.botId?.trim() ?? '';
    return boundBot !== '' && currentBot !== '' && boundBot === currentBot;
  }
  return false;
}

type UntypedApiClient = {
  GET: (
    url: string,
    init?: {
      params?: { query?: Record<string, string | undefined> };
      signal?: AbortSignal;
    },
  ) => Promise<{ data?: unknown; response: Response }>;
};

export async function fetchBotPanelModelProfiles(
  api: ApiClient,
  botId?: string,
  signal?: AbortSignal,
): Promise<BotPanelModelProfile[]> {
  const client = api as unknown as UntypedApiClient;
  const { data, response } = await client.GET('/api/v1/model-profiles', {
    ...(botId ? { params: { query: { bot_id: botId } } } : {}),
    signal,
  });
  if (response.status === 404) {
    return [];
  }
  if (!response.ok || !data) {
    throw new Error(`Unable to load model profiles (HTTP ${response.status}).`);
  }
  const rawItems = Array.isArray(data)
    ? data
    : Array.isArray((data as Record<string, unknown>).items)
      ? ((data as Record<string, unknown>).items as unknown[])
      : [];
  const parsed: BotPanelModelProfile[] = [];
  for (const entry of rawItems) {
    if (!entry || typeof entry !== 'object') continue;
    const rec = entry as Record<string, unknown>;
    const id = typeof rec.id === 'string' ? rec.id.trim() : '';
    const name = typeof rec.name === 'string' ? rec.name.trim() : '';
    if (!id || !name) continue;
    const description =
      typeof rec.description === 'string' && rec.description.trim() !== ''
        ? rec.description.trim()
        : typeof rec.instructions === 'string'
          ? rec.instructions.trim()
          : undefined;
    const deletedAt =
      typeof rec.deleted_at === 'string' && rec.deleted_at.trim() !== ''
        ? rec.deleted_at.trim()
        : undefined;
    if (deletedAt) continue;
    const ownerUserId =
      typeof rec.owner_user_id === 'string' && rec.owner_user_id.trim() !== ''
        ? rec.owner_user_id.trim()
        : undefined;
    const profileBotId =
      typeof rec.bot_id === 'string' && rec.bot_id.trim() !== ''
        ? rec.bot_id.trim()
        : undefined;
    parsed.push({
      id,
      name,
      description,
      scope: typeof rec.scope === 'string' ? rec.scope.trim() : undefined,
      owner_user_id: ownerUserId,
      bot_id: profileBotId,
      deleted_at: deletedAt,
    });
  }
  return parsed;
}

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
    throw new Error(`Unable to load bot grants (HTTP ${response.status}).`);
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

const LOCAL_MODEL_PROVIDERS = new Set([
  'local',
  'ollama',
  'lmstudio',
  'llamacpp',
  'vllm-local',
  'fake',
]);

/**
 * Formats a canonical `cloud:*` or `local:*` model reference without double-prefixing
 * when `model.id` already carries a namespace or `<provider>/` prefix.
 */
export function formatCanonicalModelRef(
  model: Pick<InferenceModel, 'id' | 'provider'>,
): string {
  const rawId = model.id.trim();
  if (rawId.startsWith('cloud:') || rawId.startsWith('local:')) {
    return rawId;
  }
  const provider = model.provider.trim();
  const scope = LOCAL_MODEL_PROVIDERS.has(provider.toLowerCase()) ? 'local' : 'cloud';
  if (rawId.includes('/')) {
    return `${scope}:${rawId}`;
  }
  return provider ? `${scope}:${provider}/${rawId}` : `${scope}:${rawId}`;
}

/**
 * Splits an `InferenceModel` into `{ engine, model, value }` for per-role bot
 * configuration without duplicating `${provider}/` when `id` is already prefixed.
 */
export function resolveRoleModelEntry(
  model: Pick<InferenceModel, 'id' | 'provider'>,
): { engine: string; model: string; value: string } {
  const rawId = model.id.trim().replace(/^(cloud|local):/, '');
  const provider = model.provider.trim();
  const slashIdx = rawId.indexOf('/');
  if (slashIdx > 0) {
    const engine = rawId.slice(0, slashIdx);
    const modelName = rawId.slice(slashIdx + 1);
    return { engine, model: modelName, value: `${engine}/${modelName}` };
  }
  const engine = provider || 'cloud';
  return { engine, model: rawId, value: `${engine}/${rawId}` };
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

export function useBotPanelModelProfilesQuery(botId: string, enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: botPanelModelProfilesQueryKey(botId),
    queryFn: ({ signal }) => fetchBotPanelModelProfiles(api, botId || undefined, signal),
    enabled,
    staleTime: 30_000,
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

function parseBotGrantItems(raw: unknown): BotGrantItem[] {
  if (!Array.isArray(raw)) {
    return [];
  }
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

export function usePutGrantsMutation(botId: string) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (
      grants: BotGrantItem[],
    ): Promise<{ grants: BotGrantItem[]; updatedBot?: Bot }> => {
      const { data, response } = await api.PUT('/api/v1/bots/{botId}/grants', {
        params: { path: { botId } },
        body: { grants },
        headers: {
          'Idempotency-Key': createIdempotencyKey('bot-grants'),
        },
      });
      if (!response.ok) {
        throw new Error(`Unable to save capability grants (HTTP ${response.status}).`);
      }
      const maybeRecord =
        data && typeof data === 'object' ? (data as Record<string, unknown>) : undefined;
      const maybeBot =
        maybeRecord && 'version' in maybeRecord ? (data as Bot) : undefined;
      const serverGrants =
        maybeRecord && Array.isArray(maybeRecord.grants)
          ? parseBotGrantItems(maybeRecord.grants)
          : grants;
      return { grants: serverGrants, updatedBot: maybeBot };
    },
    onSuccess: ({ grants, updatedBot }) => {
      queryClient.setQueryData(botPanelGrantsQueryKey(botId), grants);
      if (updatedBot) {
        queryClient.setQueryData(botPanelBotQueryKey(botId), updatedBot);
      } else {
        void queryClient.invalidateQueries({ queryKey: botPanelBotQueryKey(botId) });
      }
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
