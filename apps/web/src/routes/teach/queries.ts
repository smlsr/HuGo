import type { ApiClient, components } from '@hugo/api-client-ts';
import { createIdempotencyKey } from '../../app/api';

export type BotRecord = components['schemas']['Bot'];
export type TeachSessionRecord = components['schemas']['TeachSession'];
export type TeachDraftRecord = components['schemas']['TeachDraft'];
export type SkillTestRequest = components['schemas']['SkillTestRequest'];
export type SkillTestResponse = components['schemas']['SkillTestResponse'];

export class TeachApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly offline: boolean;

  constructor(message: string, status: number, code?: string) {
    super(message);
    this.name = 'TeachApiError';
    this.status = status;
    this.code = code;
    this.offline = status === 503 || code === 'bot_offline';
  }
}

export const teachQueryKeys = {
  all: ['teach'] as const,
  bot: (botId: string) => ['teach', 'bot', botId] as const,
  draft: (sessionId: string) => ['teach', 'draft', sessionId] as const,
};

function asRecord(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}

function readString(record: Record<string, unknown> | null, key: string): string | undefined {
  if (!record) return undefined;
  const val = record[key];
  return typeof val === 'string' && val.trim() !== '' ? val.trim() : undefined;
}

function parseProblem(error: unknown, fallback: string): { message: string; code?: string } {
  const rec = asRecord(error);
  return {
    message:
      readString(rec, 'detail') ??
      readString(rec, 'message') ??
      readString(rec, 'title') ??
      fallback,
    code: readString(rec, 'code'),
  };
}

export async function fetchTeachBot(
  api: ApiClient,
  botId: string,
  signal?: AbortSignal,
): Promise<BotRecord | null> {
  const { data, error, response } = await api.GET('/api/v1/bots/{botId}', {
    params: { path: { botId } },
    signal,
  });
  if (response.status === 404) {
    return null;
  }
  if (!response.ok || !data) {
    const parsed = parseProblem(error, `Unable to load bot (HTTP ${response.status}).`);
    throw new TeachApiError(parsed.message, response.status, parsed.code);
  }
  return data;
}

export async function startTeachSessionAction(
  api: ApiClient,
  botId: string,
  payload: {
    goal: string;
    target_mode?: 'bot_browser' | 'extension';
    start_url?: string;
    max_duration_seconds?: number;
  },
): Promise<{
  status: number;
  data?: TeachSessionRecord;
  error?: unknown;
}> {
  const body: Record<string, unknown> = {
    goal: payload.goal,
    target_mode: payload.target_mode ?? 'bot_browser',
    max_duration_seconds: payload.max_duration_seconds ?? 600,
  };
  if (payload.start_url && payload.start_url.trim() !== '') {
    body.start_url = payload.start_url.trim();
  }
  const res = await api.POST('/api/v1/bots/{botId}/teach/sessions', {
    params: {
      path: { botId },
      header: {
        'Idempotency-Key': createIdempotencyKey('teach-start'),
      },
    },
    body,
  });
  return {
    status: res.response.status,
    data: res.data,
    error: res.error,
  };
}

export async function stopTeachSessionAction(
  api: ApiClient,
  sessionId: string,
  payload: {
    reason?: 'completed' | 'cancelled' | 'timeout';
    compile?: boolean;
    events?: Array<Record<string, unknown>>;
  } = {},
): Promise<{
  status: number;
  data?: TeachSessionRecord;
  error?: unknown;
}> {
  const body: Record<string, unknown> = {
    reason: payload.reason ?? 'completed',
    compile: payload.compile ?? true,
  };
  if (payload.events && payload.events.length > 0) {
    body.events = payload.events;
  }
  const res = await api.POST('/api/v1/teach/sessions/{sessionId}/stop', {
    params: {
      path: { sessionId },
      header: {
        'Idempotency-Key': createIdempotencyKey('teach-stop'),
      },
    },
    body,
  });
  return {
    status: res.response.status,
    data: res.data,
    error: res.error,
  };
}

export async function fetchTeachDraftAction(
  api: ApiClient,
  sessionId: string,
  signal?: AbortSignal,
): Promise<{
  status: number;
  data?: TeachSessionRecord;
  error?: unknown;
}> {
  const res = await api.GET('/api/v1/teach/sessions/{sessionId}/draft', {
    params: { path: { sessionId } },
    signal,
  });
  return {
    status: res.response.status,
    data: res.data,
    error: res.error,
  };
}

export async function saveTeachDraftAction(
  api: ApiClient,
  sessionId: string,
  payload: {
    name: string;
    description?: string;
    skill_md?: string;
    replay_yaml?: string;
    enabled?: boolean;
  },
): Promise<{
  status: number;
  data?: TeachSessionRecord;
  error?: unknown;
  queued: boolean;
}> {
  const body: Record<string, unknown> = {
    name: payload.name,
    enabled: payload.enabled ?? true,
  };
  if (payload.description !== undefined) body.description = payload.description;
  if (payload.skill_md !== undefined) body.skill_md = payload.skill_md;
  if (payload.replay_yaml !== undefined) body.replay_yaml = payload.replay_yaml;

  const res = await api.POST('/api/v1/teach/sessions/{sessionId}/save', {
    params: {
      path: { sessionId },
      header: {
        'Idempotency-Key': createIdempotencyKey('teach-save'),
      },
    },
    body,
  });
  return {
    status: res.response.status,
    data: res.data,
    error: res.error,
    queued: res.response.status === 202,
  };
}

export async function testTaughtSkillAction(
  api: ApiClient,
  skillId: string,
  body: SkillTestRequest = { mode: 'validate' },
): Promise<{
  status: number;
  data?: SkillTestResponse;
  error?: unknown;
}> {
  const res = await api.POST('/api/v1/skills/{skillId}/test', {
    params: {
      path: { skillId },
      header: {
        'Idempotency-Key': createIdempotencyKey('skill-test'),
      },
    },
    body,
  });
  return {
    status: res.response.status,
    data: res.data,
    error: res.error,
  };
}
