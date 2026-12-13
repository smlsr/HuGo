import { useMutation, useQuery } from '@tanstack/react-query';
import type {
  EventMessageBlock,
  HugoEvent,
  MessageCreatedData,
  components,
} from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient, type ApiClient } from '../../app/api';

export type Bot = components['schemas']['Bot'];
export type Conversation = components['schemas']['Conversation'];
export type ModelSelection = components['schemas']['ModelSelection'];
export type InferenceModel = components['schemas']['InferenceModel'];
export type RunUsageReceipt = components['schemas']['RunUsageReceipt'];

export const chatBotQueryKey = (botId: string) => ['chat', 'bot', botId] as const;
export const chatConversationsQueryKey = (botId: string) =>
  ['chat', 'conversations', botId] as const;
export const chatMessagesQueryKey = (conversationId: string) =>
  ['chat', 'messages', conversationId] as const;
export const chatModelsQueryKey = ['chat', 'inference-models'] as const;
export const chatRunUsageQueryKey = (runId: string) => ['chat', 'run-usage', runId] as const;

export interface ParsedConversationMessage {
  id: string;
  message: MessageCreatedData;
  resolvedModel?: string;
  runId?: string;
  createdAt?: string;
}

const VALID_ROLES = new Set<MessageCreatedData['role']>([
  'user',
  'assistant',
  'system',
  'tool',
]);

function normalizeBlocks(rawBlocks: unknown, fallbackText?: string): EventMessageBlock[] {
  if (Array.isArray(rawBlocks) && rawBlocks.length > 0) {
    const out: EventMessageBlock[] = [];
    for (const item of rawBlocks) {
      if (!item || typeof item !== 'object') continue;
      const rec = item as Record<string, unknown>;
      const kind = rec.kind;
      if (
        kind === 'text' ||
        kind === 'thinking' ||
        kind === 'image' ||
        kind === 'tool_call' ||
        kind === 'tool_result'
      ) {
        out.push({
          kind,
          text: typeof rec.text === 'string' ? rec.text : undefined,
          ref: typeof rec.ref === 'string' ? rec.ref : undefined,
          mime_type: typeof rec.mime_type === 'string' ? rec.mime_type : undefined,
        });
      }
    }
    if (out.length > 0) {
      return out;
    }
  }
  return [{ kind: 'text', text: fallbackText ?? '' }];
}

/**
 * Normalizes a `listMessages` item (which follows `ConversationList` in the OpenAPI schema,
 * carrying either `role` + `blocks` or `kind` + `title` per `G-045`) into a typed `MessageCreatedData`.
 */
export function parseMessageItem(item: Conversation): ParsedConversationMessage {
  const rec = item as unknown as Record<string, unknown>;
  const rawRole =
    typeof rec.role === 'string'
      ? rec.role
      : typeof rec.kind === 'string'
        ? rec.kind
        : 'assistant';
  const role: MessageCreatedData['role'] = VALID_ROLES.has(
    rawRole as MessageCreatedData['role'],
  )
    ? (rawRole as MessageCreatedData['role'])
    : 'assistant';

  const fallbackText =
    typeof rec.text === 'string'
      ? rec.text
      : typeof item.title === 'string'
        ? item.title
        : '';

  const blocks = normalizeBlocks(rec.blocks, fallbackText);
  const resolvedModel =
    typeof rec.resolved_model === 'string' ? rec.resolved_model : undefined;
  const runId = typeof rec.run_id === 'string' ? rec.run_id : undefined;

  const resolvedId = item.id ?? `msg-${Date.now()}`;

  return {
    id: resolvedId,
    message: {
      id: resolvedId,
      role,
      blocks,
    },
    resolvedModel,
    runId,
    createdAt: item.created_at,
  };
}

export async function fetchChatBot(
  api: ApiClient,
  botId: string,
  signal?: AbortSignal,
): Promise<Bot> {
  const { data, response } = await api.GET('/api/v1/bots/{botId}', {
    params: { path: { botId } },
    signal,
  });
  if (!response.ok || !data) {
    throw new Error(
      response.status === 404
        ? 'Bot not found.'
        : `Unable to load bot (HTTP ${response.status}).`,
    );
  }
  return data;
}

export async function fetchChatConversations(
  api: ApiClient,
  botId: string,
  signal?: AbortSignal,
): Promise<Conversation[]> {
  const { data, response } = await api.GET('/api/v1/bots/{botId}/conversations', {
    params: { path: { botId }, query: { limit: 50 } },
    signal,
  });
  if (!response.ok || !data) {
    return [];
  }
  return Array.isArray(data.items) ? data.items : [];
}

export async function fetchConversationMessages(
  api: ApiClient,
  conversationId: string,
  signal?: AbortSignal,
): Promise<ParsedConversationMessage[]> {
  const { data, response } = await api.GET(
    '/api/v1/conversations/{conversationId}/messages',
    {
      params: { path: { conversationId }, query: { limit: 100 } },
      signal,
    },
  );
  if (!response.ok || !data) {
    throw new Error(
      response.status === 404
        ? 'Conversation not found.'
        : `Unable to load messages (HTTP ${response.status}).`,
    );
  }
  const items = Array.isArray(data.items) ? data.items : [];
  return items.map(parseMessageItem);
}

export async function fetchInferenceModels(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<InferenceModel[]> {
  const { data, response } = await api.GET('/api/v1/inference/models', { signal });
  if (!response.ok || !data) {
    return [];
  }
  return Array.isArray(data.items) ? data.items : [];
}

export async function fetchRunUsageReceipt(
  api: ApiClient,
  runId: string,
  signal?: AbortSignal,
): Promise<RunUsageReceipt> {
  const { data, response } = await api.GET('/api/v1/runs/{runId}/usage', {
    params: { path: { runId } },
    signal,
  });
  if (!response.ok || !data) {
    throw new Error(`Unable to load run usage receipt (HTTP ${response.status}).`);
  }
  return data;
}

export function useChatBotQuery(botId: string, enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: chatBotQueryKey(botId),
    queryFn: ({ signal }) => fetchChatBot(api, botId, signal),
    enabled: enabled && botId !== '',
    staleTime: 15_000,
  });
}

export function useChatConversationsQuery(botId: string, enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: chatConversationsQueryKey(botId),
    queryFn: ({ signal }) => fetchChatConversations(api, botId, signal),
    enabled: enabled && botId !== '',
    staleTime: 15_000,
  });
}

export function useChatMessagesQuery(conversationId: string, enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: chatMessagesQueryKey(conversationId),
    queryFn: ({ signal }) => fetchConversationMessages(api, conversationId, signal),
    enabled: enabled && conversationId !== '',
    staleTime: 5_000,
  });
}

export function useInferenceModelsQuery(enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: chatModelsQueryKey,
    queryFn: ({ signal }) => fetchInferenceModels(api, signal),
    enabled,
    staleTime: 60_000,
  });
}

export function useRunUsageQuery(runId: string | null, enabled = false) {
  const api = useApiClient();
  return useQuery({
    queryKey: chatRunUsageQueryKey(runId ?? ''),
    queryFn: ({ signal }) => fetchRunUsageReceipt(api, runId!, signal),
    enabled: enabled && runId !== null && runId !== '',
    staleTime: 30_000,
  });
}

export interface SendMessageOutcome {
  status: number;
  queued: boolean;
  runId?: string;
  messageId?: string;
  selectionId?: string;
  resolvedModel?: string;
  retriedAfterStageExpired?: boolean;
}

export interface SendMessageInput {
  conversationId: string;
  text: string;
  attachmentRefs?: Array<{ ref: string; name: string; mimeType: string }>;
  selection?: ModelSelection;
  selectionId?: string;
  researchMode?: boolean;
}

/**
 * Posts a user turn via `POST /api/v1/conversations/{conversationId}/messages` with an
 * `Idempotency-Key`. Handles `202` queued delivery and transparently retries once on
 * `410 stage_expired` by dropping the stale `selection_id` (`CR-010`).
 */
export async function sendConversationMessage(
  api: ApiClient,
  input: SendMessageInput,
): Promise<SendMessageOutcome> {
  const blocks: EventMessageBlock[] = [];
  if (input.text.trim() !== '') {
    blocks.push({ kind: 'text', text: input.text.trim() });
  }
  for (const att of input.attachmentRefs ?? []) {
    blocks.push({ kind: 'image', ref: att.ref, mime_type: att.mimeType });
  }

  const execute = async (includeSelectionId: boolean) => {
    const body: Record<string, unknown> = {
      blocks,
      ...(input.selection ? { selection: input.selection } : {}),
      ...(includeSelectionId && input.selectionId
        ? { selection_id: input.selectionId }
        : {}),
      ...(input.researchMode ? { mode: 'research' } : {}),
    };
    return api.POST('/api/v1/conversations/{conversationId}/messages', {
      params: { path: { conversationId: input.conversationId } },
      body,
      headers: {
        'Idempotency-Key': createIdempotencyKey('msg-send'),
      },
    });
  };

  let res = await execute(true);
  let retriedAfterStageExpired = false;

  if (res.response.status === 410 && input.selectionId) {
    retriedAfterStageExpired = true;
    res = await execute(false);
  }

  if (!res.response.ok && res.response.status !== 202) {
    throw new Error(
      res.response.status === 403
        ? 'You do not have permission to send messages in this conversation.'
        : `Unable to send message (HTTP ${res.response.status}).`,
    );
  }

  const record = (res.data ?? {}) as Record<string, unknown>;
  const runId =
    res.response.headers.get('X-Hugo-Run-Id') ??
    (typeof record.run_id === 'string' ? record.run_id : undefined);
  const messageId =
    res.response.headers.get('X-Hugo-Message-Id') ??
    (typeof record.message_id === 'string'
      ? record.message_id
      : typeof record.id === 'string'
        ? record.id
        : undefined);
  const selectionId =
    res.response.headers.get('X-Hugo-Selection-Id') ??
    (typeof record.selection_id === 'string' ? record.selection_id : undefined);
  const resolvedModel =
    typeof record.resolved_model === 'string' ? record.resolved_model : undefined;

  return {
    status: res.response.status,
    queued: res.response.status === 202,
    runId,
    messageId,
    selectionId,
    resolvedModel,
    retriedAfterStageExpired,
  };
}

export function useSendMessageMutation() {
  const api = useApiClient();
  return useMutation({
    mutationFn: (input: SendMessageInput) => sendConversationMessage(api, input),
  });
}

export function useCreateConversationMutation() {
  const api = useApiClient();
  return useMutation({
    mutationFn: async ({
      botId,
      title,
      selection,
    }: {
      botId: string;
      title?: string;
      selection?: ModelSelection;
    }): Promise<Conversation> => {
      const { data, response } = await api.POST('/api/v1/bots/{botId}/conversations', {
        params: { path: { botId } },
        body: {
          kind: 'direct',
          ...(title ? { title } : {}),
          ...(selection ? { selection } : {}),
        },
        headers: {
          'Idempotency-Key': createIdempotencyKey('conv-new'),
        },
      });
      if (!response.ok || !data) {
        throw new Error(`Unable to start a new conversation (HTTP ${response.status}).`);
      }
      return data;
    },
  });
}

export function useCancelRunMutation() {
  const api = useApiClient();
  return useMutation({
    mutationFn: async (runId: string): Promise<void> => {
      const { response } = await api.POST('/api/v1/runs/{runId}/cancel', {
        params: { path: { runId } },
        body: {},
        headers: {
          'Idempotency-Key': createIdempotencyKey('run-cancel'),
        },
      });
      if (!response.ok) {
        throw new Error(`Unable to stop run (HTTP ${response.status}).`);
      }
    },
  });
}

export function useUploadAttachmentMutation() {
  const api = useApiClient();
  return useMutation({
    mutationFn: async (
      file: File,
    ): Promise<{ ref: string; name: string; mimeType: string }> => {
      const mimeType = file.type || 'application/octet-stream';
      const { data, response } = await api.POST('/api/v1/blobs/uploads', {
        body: {
          filename: file.name,
          mime_type: mimeType,
          size_bytes: file.size,
        },
        headers: {
          'Idempotency-Key': createIdempotencyKey('blob-upload'),
        },
      });
      if (!response.ok || !data) {
        throw new Error(`Unable to upload ${file.name} (HTTP ${response.status}).`);
      }
      const record = data as Record<string, unknown>;
      const ref =
        (typeof record.ref === 'string' && record.ref) ||
        (typeof record.blob_id === 'string' && `blob:${record.blob_id}`) ||
        (typeof record.id === 'string' && `blob:${record.id}`) ||
        `blob:${file.name}`;
      return { ref, name: file.name, mimeType };
    },
  });
}

/**
 * Parses Server-Sent Events (`text/event-stream`) from `GET /api/v1/runs/{runId}/events`
 * and invokes `onEvent` for every valid JSON `HugoEvent` frame.
 */
export async function consumeRunEventStream(
  api: ApiClient,
  runId: string,
  onEvent: (event: HugoEvent) => void,
  signal: AbortSignal,
): Promise<void> {
  const { response } = await api.GET('/api/v1/runs/{runId}/events', {
    params: { path: { runId } },
    parseAs: 'stream',
    signal,
  });

  if (!response.ok || !response.body) {
    return;
  }

  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';

  try {
    while (!signal.aborted) {
      const { done, value } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });

      const chunks = buffer.split('\n\n');
      buffer = chunks.pop() ?? '';

      for (const chunk of chunks) {
        const dataLines = chunk
          .split('\n')
          .filter((line) => line.startsWith('data:'))
          .map((line) => line.slice(5).trim());
        if (dataLines.length === 0) continue;
        const payload = dataLines.join('\n');
        if (!payload || payload === '[DONE]') continue;
        try {
          const parsed = JSON.parse(payload) as HugoEvent;
          if (parsed && typeof parsed.type === 'string') {
            onEvent(parsed);
          }
        } catch {
          // Ignore malformed SSE frames.
        }
      }
    }
  } finally {
    try {
      await reader.cancel();
    } catch {
      // Ignore stream close errors.
    }
  }
}

export function formatMicrosUsd(micros: number): string {
  const dollars = micros / 1_000_000;
  if (dollars === 0) return '$0.00';
  if (dollars < 0.01) return `$${dollars.toFixed(4)}`;
  return `$${dollars.toFixed(2)}`;
}
