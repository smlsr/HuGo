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

export interface ModelPolicyViolationError extends Error {
  modelPolicyViolation: true;
  detail?: string;
}

export function isPlanLimitError(err: unknown): err is PlanLimitError {
  return Boolean(err && typeof err === 'object' && (err as { planLimit?: boolean }).planLimit);
}

export function isModelPolicyViolationError(
  err: unknown,
): err is ModelPolicyViolationError {
  return Boolean(
    err &&
      typeof err === 'object' &&
      (err as { modelPolicyViolation?: boolean }).modelPolicyViolation,
  );
}

function extractProblemCode(problem?: unknown): string {
  if (!problem || typeof problem !== 'object') {
    return '';
  }
  const rec = problem as Record<string, unknown>;
  if (typeof rec.code === 'string' && rec.code.trim() !== '') {
    return rec.code.trim().toLowerCase();
  }
  if (typeof rec.error === 'string' && rec.error.trim() !== '') {
    return rec.error.trim().toLowerCase();
  }
  return '';
}

function extractProblemDetail(problem: unknown, fallback: string): string {
  if (problem && typeof problem === 'object') {
    const rec = problem as Record<string, unknown>;
    if (typeof rec.detail === 'string' && rec.detail.trim() !== '') {
      return rec.detail;
    }
  }
  return fallback;
}

export async function fetchBotTemplates(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<RegistryPluginSummary[]> {
  const { data, response } = await api.GET('/api/v1/registry/plugins', {
    params: { query: { q: 'template', limit: 20 } },
    signal,
  });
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
  const detail = extractProblemDetail(
    problem,
    'Your current workspace plan has reached its bot limit. Upgrade your plan to add another bot.',
  );
  const err = new Error(detail) as PlanLimitError;
  err.planLimit = true;
  err.detail = detail;
  return err;
}

function makeModelPolicyViolationError(problem?: unknown): ModelPolicyViolationError {
  const detail = extractProblemDetail(
    problem,
    'The selected model configuration violates your workspace model policy.',
  );
  const err = new Error(detail) as ModelPolicyViolationError;
  err.modelPolicyViolation = true;
  err.detail = detail;
  return err;
}

export interface InsufficientCreditError extends Error {
  insufficientCredit: true;
  detail?: string;
}

export function isInsufficientCreditError(
  err: unknown,
): err is InsufficientCreditError {
  return Boolean(
    err &&
      typeof err === 'object' &&
      (err as { insufficientCredit?: boolean }).insufficientCredit,
  );
}

function makeInsufficientCreditError(problem?: unknown): InsufficientCreditError {
  const detail = extractProblemDetail(
    problem,
    'Insufficient workspace inference credit to complete this request. Add credits or upgrade your plan.',
  );
  const err = new Error(detail) as InsufficientCreditError;
  err.insufficientCredit = true;
  err.detail = detail;
  return err;
}

function throwForBotWriteFailure(
  status: number,
  problem: unknown,
  action: 'create' | 'import',
): never {
  const code = extractProblemCode(problem);
  if (code === 'bot_limit') {
    throw makePlanLimitError(problem);
  }
  if (code === 'model_policy_violation') {
    throw makeModelPolicyViolationError(problem);
  }
  if (code === 'insufficient_credit' || status === 402) {
    throw makeInsufficientCreditError(problem);
  }
  if (status === 403) {
    throw new Error(
      action === 'import'
        ? 'You do not have permission to import bots.'
        : 'You do not have permission to create bots.',
    );
  }
  if (action === 'import' && status === 422) {
    throw new Error('The selected file is not a valid HUGO bot bundle.');
  }
  throw new Error(
    action === 'import'
      ? `Unable to import bot (HTTP ${status}).`
      : `Unable to create bot (HTTP ${status}).`,
  );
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
      if (!response.ok || !data) {
        throwForBotWriteFailure(response.status, error, 'create');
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
      if (!response.ok || !data) {
        throwForBotWriteFailure(response.status, error, 'import');
      }
      return data;
    },
  });
}

/**
 * Resolves the post-create destination: starts a direct conversation if permitted,
 * falling back cleanly to the bot panel when conversation creation fails or is denied.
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
    try {
      const res = await api.POST('/api/v1/bots/{botId}/conversations', {
        params: { path: { botId } },
        body: { kind: 'direct', title: `Getting started with ${botName}` },
        headers: { 'Idempotency-Key': createIdempotencyKey('newbot-conv') },
      });
      if (res.response.ok && res.data?.id) {
        return `/bots/${encodeURIComponent(botId)}/c/${encodeURIComponent(res.data.id)}`;
      }
    } catch {
      // Bot creation succeeded; fall back to bot panel instead of risking duplicate creates.
    }
  }
  return `/bots/${encodeURIComponent(botId)}/panel`;
}
