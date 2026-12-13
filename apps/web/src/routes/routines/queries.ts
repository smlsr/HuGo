import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';

export type Bot = components['schemas']['Bot'];
export type Routine = components['schemas']['Routine'];
export type RoutineTrigger = components['schemas']['RoutineTrigger'];
export type RoutineStep = components['schemas']['RoutineStep'];
export type RoutineRunStepsPage = components['schemas']['RoutineRunStepsPage'];
export type RoutineStepRun = components['schemas']['RoutineStepRun'];
export type WebhookEndpoint = components['schemas']['WebhookEndpoint'];
export type ApiProblem = components['schemas']['Problem'];

export interface RoutineApiError extends Error {
  status?: number;
  code?: string;
  offline?: boolean;
}

export function createRoutineApiError(
  error: unknown,
  status: number | undefined,
  fallbackMessage: string,
): RoutineApiError {
  const errRecord =
    error !== null && typeof error === 'object' && !Array.isArray(error)
      ? (error as Record<string, unknown>)
      : null;

  const baseDetail =
    typeof errRecord?.detail === 'string' && errRecord.detail.trim() !== ''
      ? errRecord.detail.trim()
      : typeof errRecord?.title === 'string' && errRecord.title.trim() !== ''
        ? errRecord.title.trim()
        : fallbackMessage;

  const pointer =
    typeof errRecord?.pointer === 'string' && errRecord.pointer.trim() !== ''
      ? errRecord.pointer.trim()
      : undefined;

  const detail = pointer ? `${baseDetail} (${pointer})` : baseDetail;

  const code =
    typeof errRecord?.code === 'string' && errRecord.code.trim() !== ''
      ? errRecord.code.trim()
      : undefined;

  const err = new Error(detail) as RoutineApiError;
  err.status = status;
  err.code = code;
  err.offline = status === 503 && code === 'bot_offline';
  return err;
}

export function isOfflineApiError(error: unknown): boolean {
  if (error === null || error === undefined) {
    return false;
  }
  if (typeof error === 'object') {
    const rec = error as { offline?: boolean; status?: number; code?: string; name?: string };
    if (rec.offline === true) return true;
    if (rec.status === 503 && rec.code === 'bot_offline') return true;
    if (rec.name === 'TypeError' && typeof navigator !== 'undefined' && !navigator.onLine) {
      return true;
    }
  }
  return false;
}

export const routineQueryKeys = {
  bots: ['routines', 'bots'] as const,
  list: (botId: string) => ['routines', 'list', botId] as const,
  detail: (routineId: string) => ['routines', 'detail', routineId] as const,
  runs: (routineId: string) => ['routines', 'runs', routineId] as const,
  runSteps: (routineId: string, fireId: string) =>
    ['routines', 'run-steps', routineId, fireId] as const,
  webhook: (routineId: string) => ['routines', 'webhook', routineId] as const,
};

export function useRoutineBotsQuery(enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: routineQueryKeys.bots,
    enabled,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/bots', { signal });
      if (!response.ok || !data) {
        throw createRoutineApiError(error, response.status, `Unable to load bots (HTTP ${response.status}).`);
      }
      return data.items;
    },
  });
}

export function useRoutinesQuery(botId: string | undefined, enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: routineQueryKeys.list(botId ?? ''),
    enabled: enabled && Boolean(botId),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/bots/{botId}/routines', {
        params: { path: { botId: botId! } },
        signal,
      });
      if (!response.ok || !data) {
        throw createRoutineApiError(
          error,
          response.status,
          `Unable to load routines (HTTP ${response.status}).`,
        );
      }
      return data.items;
    },
  });
}

export function useRoutineQuery(routineId: string | undefined, enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: routineQueryKeys.detail(routineId ?? ''),
    enabled: enabled && Boolean(routineId),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/routines/{routineId}', {
        params: { path: { routineId: routineId! } },
        signal,
      });
      if (!response.ok || !data) {
        throw createRoutineApiError(
          error,
          response.status,
          `Unable to load routine details (HTTP ${response.status}).`,
        );
      }
      return data;
    },
  });
}

export function useCreateRoutineMutation(botId: string | undefined) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: Record<string, unknown>) => {
      if (!botId) {
        throw createRoutineApiError(null, 400, 'Select a bot before saving a routine.');
      }
      const { data, error, response } = await api.POST('/api/v1/bots/{botId}/routines', {
        params: {
          path: { botId },
          header: { 'Idempotency-Key': createIdempotencyKey('routine-create') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createRoutineApiError(
          error,
          response.status,
          `Unable to create routine (HTTP ${response.status}).`,
        );
      }
      return { routine: data, queued: response.status === 202 || data.queued === true };
    },
    onSuccess: async () => {
      if (botId) {
        await queryClient.invalidateQueries({ queryKey: routineQueryKeys.list(botId) });
      }
    },
  });
}

export function useUpdateRoutineMutation(botId: string | undefined) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      routineId,
      body,
    }: {
      routineId: string;
      body: Record<string, unknown>;
    }) => {
      const { data, error, response } = await api.PATCH('/api/v1/routines/{routineId}', {
        params: {
          path: { routineId },
          header: { 'Idempotency-Key': createIdempotencyKey('routine-update') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createRoutineApiError(
          error,
          response.status,
          `Unable to update routine (HTTP ${response.status}).`,
        );
      }
      return { routine: data, queued: response.status === 202 || data.queued === true };
    },
    onSuccess: async (_res, variables) => {
      if (botId) {
        await queryClient.invalidateQueries({ queryKey: routineQueryKeys.list(botId) });
      }
      await queryClient.invalidateQueries({
        queryKey: routineQueryKeys.detail(variables.routineId),
      });
    },
  });
}

export function useDeleteRoutineMutation(botId: string | undefined) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (routineId: string) => {
      const { error, response } = await api.DELETE('/api/v1/routines/{routineId}', {
        params: {
          path: { routineId },
          header: { 'Idempotency-Key': createIdempotencyKey('routine-delete') },
        },
      });
      if (!response.ok) {
        throw createRoutineApiError(
          error,
          response.status,
          `Unable to delete routine (HTTP ${response.status}).`,
        );
      }
      return routineId;
    },
    onSuccess: async () => {
      if (botId) {
        await queryClient.invalidateQueries({ queryKey: routineQueryKeys.list(botId) });
      }
    },
  });
}

export function useRunRoutineNowMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      routineId,
      body = {},
    }: {
      routineId: string;
      body?: Record<string, unknown>;
    }) => {
      const { data, error, response } = await api.POST('/api/v1/routines/{routineId}/run', {
        params: {
          path: { routineId },
          header: { 'Idempotency-Key': createIdempotencyKey('routine-run') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createRoutineApiError(
          error,
          response.status,
          `Unable to run routine (HTTP ${response.status}).`,
        );
      }
      return { run: data, queued: response.status === 202 || data.queued === true };
    },
    onSuccess: async (_res, variables) => {
      await queryClient.invalidateQueries({
        queryKey: routineQueryKeys.runs(variables.routineId),
      });
    },
  });
}

export function useRoutineRunsQuery(routineId: string | undefined, enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: routineQueryKeys.runs(routineId ?? ''),
    enabled: enabled && Boolean(routineId),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/routines/{routineId}/runs', {
        params: { path: { routineId: routineId! } },
        signal,
      });
      if (!response.ok || !data) {
        throw createRoutineApiError(
          error,
          response.status,
          `Unable to load routine runs (HTTP ${response.status}).`,
        );
      }
      return data.items;
    },
  });
}

export function useRoutineRunStepsQuery(
  routineId: string | undefined,
  fireId: string | undefined,
  enabled = true,
) {
  const api = useApiClient();
  return useQuery({
    queryKey: routineQueryKeys.runSteps(routineId ?? '', fireId ?? ''),
    enabled: enabled && Boolean(routineId && fireId),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET(
        '/api/v1/routines/{routineId}/runs/{fireId}/steps',
        {
          params: { path: { routineId: routineId!, fireId: fireId! } },
          signal,
        },
      );
      if (!response.ok || !data) {
        throw createRoutineApiError(
          error,
          response.status,
          `Unable to load routine step runs (HTTP ${response.status}).`,
        );
      }
      return data;
    },
  });
}

export type RoutineWebhookQueryResult =
  | { status: 'ok'; endpoint: WebhookEndpoint }
  | { status: 'not_found'; endpoint: null }
  | { status: 'unimplemented'; endpoint: null };

export function useRoutineWebhookQuery(routineId: string | undefined, enabled = true) {
  const api = useApiClient();
  return useQuery<RoutineWebhookQueryResult>({
    queryKey: routineQueryKeys.webhook(routineId ?? ''),
    enabled: enabled && Boolean(routineId),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/routines/{routineId}/webhook', {
        params: { path: { routineId: routineId! } },
        signal,
      });
      if (response.status === 501) {
        return { status: 'unimplemented', endpoint: null };
      }
      if (response.status === 404) {
        return { status: 'not_found', endpoint: null };
      }
      if (!response.ok || !data) {
        throw createRoutineApiError(
          error,
          response.status,
          `Unable to load webhook endpoint (HTTP ${response.status}).`,
        );
      }
      return { status: 'ok', endpoint: data };
    },
  });
}

export function useRotateRoutineWebhookMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (routineId: string) => {
      const { data, error, response } = await api.POST(
        '/api/v1/routines/{routineId}/webhook:rotate',
        {
          params: {
            path: { routineId },
            header: { 'Idempotency-Key': createIdempotencyKey('webhook-rotate') },
          },
          body: {},
        },
      );
      if (response.status === 501) {
        throw createRoutineApiError(error, 501, 'Webhook rotation not available yet.');
      }
      if (!response.ok || !data) {
        throw createRoutineApiError(
          error,
          response.status,
          `Unable to rotate webhook secret (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async (_res, routineId) => {
      await queryClient.invalidateQueries({
        queryKey: routineQueryKeys.webhook(routineId),
      });
    },
  });
}
