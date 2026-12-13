import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type {
  EventMessageBlock,
  HugoEvent,
  MessageCreatedData,
  components,
} from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient, type ApiClient } from '../../app/api';

export type Bot = components['schemas']['Bot'];
export type BotTask = components['schemas']['BotTask'];
export type Conversation = components['schemas']['Conversation'];
export type ModelSelection = components['schemas']['ModelSelection'];
export type InferenceModel = components['schemas']['InferenceModel'];
export type RunUsageReceipt = components['schemas']['RunUsageReceipt'];

export interface SavedModelProfile {
  id: string;
  name: string;
  description: string;
  scope?: string;
  owner_user_id?: string;
  bot_id?: string;
  deleted_at?: string;
  instructions?: string;
}

export function isChatModelProfileSelectable(
  profile: Pick<SavedModelProfile, 'scope' | 'owner_user_id' | 'bot_id' | 'deleted_at'>,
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

export const chatBotQueryKey = (botId: string) => ['chat', 'bot', botId] as const;
export const chatBotTasksQueryKey = (botId: string) => ['chat', 'tasks', botId] as const;
export const chatConversationsQueryKey = (botId: string) =>
  ['chat', 'conversations', botId] as const;
export const chatMessagesQueryKey = (conversationId: string) =>
  ['chat', 'messages', conversationId] as const;
export const chatModelsQueryKey = ['chat', 'inference-models'] as const;
export const chatModelProfilesQueryKey = (botId: string) =>
  ['chat', 'model-profiles', botId] as const;
export const chatRunUsageQueryKey = (runId: string) => ['chat', 'run-usage', runId] as const;

type UntypedApiClient = {
  GET: (
    url: string,
    init?: {
      params?: { query?: Record<string, string | undefined> };
      signal?: AbortSignal;
    },
  ) => Promise<{ data?: unknown; response: Response }>;
  POST: (
    url: string,
    init?: {
      body?: unknown;
      headers?: Record<string, string>;
      signal?: AbortSignal;
    },
  ) => Promise<{ data?: unknown; response: Response }>;
};

function parseModelProfileItem(raw: unknown): SavedModelProfile | null {
  if (!raw || typeof raw !== 'object') return null;
  const rec = raw as Record<string, unknown>;
  const id = typeof rec.id === 'string' ? rec.id.trim() : '';
  const name = typeof rec.name === 'string' ? rec.name.trim() : '';
  if (!id || !name) return null;
  const deletedAt =
    typeof rec.deleted_at === 'string' && rec.deleted_at.trim() !== ''
      ? rec.deleted_at.trim()
      : undefined;
  if (deletedAt) return null;
  const instructions =
    typeof rec.instructions === 'string' ? rec.instructions.trim() : undefined;
  const description =
    (typeof rec.description === 'string' && rec.description.trim() !== ''
      ? rec.description.trim()
      : instructions) ?? '';
  const scope =
    typeof rec.scope === 'string' && rec.scope.trim() !== '' ? rec.scope.trim() : undefined;
  const ownerUserId =
    typeof rec.owner_user_id === 'string' && rec.owner_user_id.trim() !== ''
      ? rec.owner_user_id.trim()
      : undefined;
  const profileBotId =
    typeof rec.bot_id === 'string' && rec.bot_id.trim() !== ''
      ? rec.bot_id.trim()
      : undefined;
  return {
    id,
    name,
    description,
    scope,
    owner_user_id: ownerUserId,
    bot_id: profileBotId,
    deleted_at: deletedAt,
    instructions,
  };
}

function slugifyProfileName(name: string): string {
  const base = name
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 40);
  const suffix = Math.random().toString(36).slice(2, 8);
  return `${base || 'profile'}-${suffix}`;
}

export async function fetchChatModelProfiles(
  api: ApiClient,
  botId?: string,
  signal?: AbortSignal,
): Promise<SavedModelProfile[]> {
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
  const parsed: SavedModelProfile[] = [];
  for (const item of rawItems) {
    const profile = parseModelProfileItem(item);
    if (profile) parsed.push(profile);
  }
  return parsed;
}

export function useChatModelProfilesQuery(botId: string, enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: chatModelProfilesQueryKey(botId),
    queryFn: ({ signal }) => fetchChatModelProfiles(api, botId || undefined, signal),
    enabled,
    staleTime: 30_000,
  });
}

export interface CreateModelProfileInput {
  name: string;
  instructions: string;
  fallbackModelRef?: string;
  defaultReasoningEffort?: NonNullable<ModelSelection['reasoning_effort']>;
}

export function useCreateModelProfileMutation(botId: string, currentUserId?: string) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (input: CreateModelProfileInput): Promise<SavedModelProfile> => {
      const client = api as unknown as UntypedApiClient;
      const trimmedInstructions = input.instructions.trim();
      const trimmedName = (input.name.trim() || trimmedInstructions.slice(0, 48)).slice(0, 64);
      const { data, response } = await client.POST('/api/v1/model-profiles', {
        body: {
          scope: 'user',
          name: trimmedName,
          slug: slugifyProfileName(trimmedName),
          description: trimmedInstructions.slice(0, 160),
          instructions: trimmedInstructions,
          fallback_model_ref: input.fallbackModelRef ?? 'cloud:hugo/smart',
          default_reasoning_effort: input.defaultReasoningEffort ?? 'auto',
        },
        headers: {
          'Idempotency-Key': createIdempotencyKey('model-profile'),
        },
      });
      if (!response.ok || !data) {
        throw new Error(`Unable to save model profile (HTTP ${response.status}).`);
      }
      const saved = parseModelProfileItem(data);
      if (!saved) {
        throw new Error('Server returned an invalid model profile payload.');
      }
      if (saved.scope === 'user' && !saved.owner_user_id && currentUserId) {
        return { ...saved, owner_user_id: currentUserId };
      }
      return saved;
    },
    onSuccess: (saved) => {
      queryClient.setQueryData<SavedModelProfile[]>(
        chatModelProfilesQueryKey(botId),
        (prev) => {
          const list = prev ?? [];
          return list.some((p) => p.id === saved.id) ? list : [...list, saved];
        },
      );
    },
  });
}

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

export function normalizeTaskSlug(value: string): string {
  return value
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '');
}

export function isAutoCreatedPlaceholderTitle(title?: string | null): boolean {
  const trimmed = (title ?? '').trim().toLowerCase();
  return trimmed.startsWith('chat with ');
}

export function matchTaskConversationId(
  task: Pick<BotTask, 'task_name' | 'task_slug'>,
  conversations: readonly Conversation[],
): string | undefined {
  const taskName = (task.task_name ?? '').trim().toLowerCase();
  const taskSlug = task.task_slug.trim().toLowerCase();
  // Scan newest ULID first and skip agent-to-agent direct_message DMs.
  for (let i = conversations.length - 1; i >= 0; i -= 1) {
    const conv = conversations[i];
    const id = conv?.id?.trim();
    if (!id) continue;
    const kind = (conv.kind ?? 'direct').trim();
    if (kind === 'direct_message') continue;
    const title = (conv.title ?? '').trim();
    if (!title) continue;
    if (taskName !== '' && title.toLowerCase() === taskName) {
      return id;
    }
    if (taskSlug !== '' && normalizeTaskSlug(title) === taskSlug) {
      return id;
    }
  }
  return undefined;
}

export function pickFallbackPopulatedConversation(
  conversations: readonly Conversation[],
  currentConversationId: string,
): Conversation | undefined {
  const candidates = conversations.filter((conv) => {
    const id = conv.id?.trim() ?? '';
    if (!id || id === currentConversationId) {
      return false;
    }
    const kind = (conv.kind ?? 'direct').trim();
    if (kind !== 'direct') {
      return false;
    }
    return !isAutoCreatedPlaceholderTitle(conv.title);
  });
  if (candidates.length === 0) {
    return undefined;
  }
  // Conversations return sorted by ULID ascending; pick the newest (highest ULID) candidate.
  return candidates[candidates.length - 1];
}

export async function fetchChatConversations(
  api: ApiClient,
  botId: string,
  signal?: AbortSignal,
): Promise<Conversation[]> {
  const all: Conversation[] = [];
  let cursor: string | undefined;
  for (let page = 0; page < 100; page += 1) {
    const { data, response } = await api.GET('/api/v1/bots/{botId}/conversations', {
      params: {
        path: { botId },
        query: cursor ? { limit: 100, cursor } : { limit: 100 },
      },
      signal,
    });
    if (!response.ok || !data) {
      if (page === 0 && response.status === 404) {
        return [];
      }
      throw new Error(`Unable to load conversations (HTTP ${response.status}).`);
    }
    const items = Array.isArray(data.items) ? data.items : [];
    for (const item of items) {
      if (item.id && !all.some((existing) => existing.id === item.id)) {
        all.push(item);
      }
    }
    const next = typeof data.next_cursor === 'string' ? data.next_cursor.trim() : '';
    if (!next || next === cursor) {
      break;
    }
    cursor = next;
  }
  return all;
}

export async function fetchChatBotTasks(
  api: ApiClient,
  botId: string,
  signal?: AbortSignal,
): Promise<BotTask[]> {
  const all: BotTask[] = [];
  let cursor: string | undefined;
  for (let page = 0; page < 5; page += 1) {
    const { data, response } = await api.GET('/api/v1/bots/{botId}/tasks', {
      params: {
        path: { botId },
        query: cursor ? { limit: 50, cursor } : { limit: 50 },
      },
      signal,
    });
    if (!response.ok || !data) {
      return all;
    }
    const items = Array.isArray(data.items) ? data.items : [];
    for (const item of items) {
      if (!all.some((existing) => existing.task_slug === item.task_slug)) {
        all.push(item);
      }
    }
    const next = typeof data.next_cursor === 'string' ? data.next_cursor.trim() : '';
    if (!next || next === cursor) {
      break;
    }
    cursor = next;
  }
  return all;
}

export async function fetchRunConversationId(
  api: ApiClient,
  runId: string,
  signal?: AbortSignal,
): Promise<string | undefined> {
  const trimmed = runId.trim();
  if (!trimmed) {
    return undefined;
  }
  const { data, response } = await api.GET('/api/v1/runs/{runId}', {
    params: { path: { runId: trimmed } },
    signal,
  });
  if (!response.ok || !data) {
    return undefined;
  }
  return typeof data.conversation_id === 'string' && data.conversation_id.trim() !== ''
    ? data.conversation_id.trim()
    : undefined;
}

export async function fetchConversationDetail(
  api: ApiClient,
  conversationId: string,
  signal?: AbortSignal,
): Promise<Conversation | undefined> {
  const trimmed = conversationId.trim();
  if (!trimmed) {
    return undefined;
  }
  const { data, response } = await api.GET('/api/v1/conversations/{conversationId}', {
    params: { path: { conversationId: trimmed } },
    signal,
  });
  if (!response.ok || !data) {
    return undefined;
  }
  return data;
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

export function useChatBotTasksQuery(botId: string, enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: chatBotTasksQueryKey(botId),
    queryFn: ({ signal }) => fetchChatBotTasks(api, botId, signal),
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
  /**
   * Explicit single-use staged prompt ID (CR-010/F22). NEVER sent alongside typed
   * `blocks` or inline `selection` because the server discards typed blocks whenever
   * `selection_id` is present (`conversations/handlers.go`).
   */
  stagedSelectionId?: string;
  researchMode?: boolean;
}

/**
 * Posts a user turn via `POST /api/v1/conversations/{conversationId}/messages` with an
 * `Idempotency-Key`. Typed sends always transmit `{ blocks, selection? }` and never
 * `selection_id`. When an explicit staged send (`stagedSelectionId`) returns `410
 * stage_expired`, retries once cleanly ONLY when non-empty fallback `blocks` exist;
 * when `blocks.length === 0`, surfaces the `410` error cleanly instead of sending `{ blocks: [] }`.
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

  const useStagedFirst = Boolean(input.stagedSelectionId);

  const execute = async (useStaged: boolean) => {
    const body: Record<string, unknown> =
      useStaged && input.stagedSelectionId
        ? {
            selection_id: input.stagedSelectionId,
            ...(input.researchMode ? { mode: 'research' } : {}),
          }
        : {
            blocks,
            ...(input.selection ? { selection: input.selection } : {}),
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

  let res = await execute(useStagedFirst);
  let retriedAfterStageExpired = false;

  if (res.response.status === 410 && useStagedFirst) {
    if (blocks.length === 0) {
      throw new Error(
        'The staged selection expired (HTTP 410). Please re-enter or re-upload your message and try again.',
      );
    }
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
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: SendMessageInput) => sendConversationMessage(api, input),
    onSuccess: (_outcome, variables) => {
      void queryClient.invalidateQueries({
        queryKey: chatMessagesQueryKey(variables.conversationId),
        refetchType: 'none',
      });
    },
  });
}

export function useCreateConversationMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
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
    onSuccess: (created, variables) => {
      queryClient.setQueryData<Conversation[]>(
        chatConversationsQueryKey(variables.botId),
        (prev) => {
          const list = prev ?? [];
          if (!created.id || list.some((item) => item.id === created.id)) {
            return list;
          }
          return [...list, created];
        },
      );
      void queryClient.invalidateQueries({
        queryKey: chatConversationsQueryKey(variables.botId),
      });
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

async function readFileBytes(file: File): Promise<Uint8Array> {
  if (typeof file.arrayBuffer === 'function') {
    return new Uint8Array(await file.arrayBuffer());
  }
  return new Uint8Array(await new Response(file).arrayBuffer());
}

async function computeSha256Hex(bytes: Uint8Array): Promise<string> {
  const subtle = globalThis.crypto?.subtle;
  if (!subtle) {
    throw new Error('Web Crypto SHA-256 is unavailable in this browser context.');
  }
  const view = bytes.byteOffset === 0 && bytes.byteLength === bytes.buffer.byteLength
    ? (bytes.buffer as ArrayBuffer)
    : bytes.slice().buffer;
  const digest = await subtle.digest('SHA-256', view);
  return Array.from(new Uint8Array(digest), (b) => b.toString(16).padStart(2, '0')).join('');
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

export interface UploadAttachmentInput {
  file: File;
  botId?: string;
  uploadFetch?: typeof fetch;
}

export function useUploadAttachmentMutation() {
  const api = useApiClient();
  return useMutation({
    mutationFn: async (
      input: File | UploadAttachmentInput,
    ): Promise<{ ref: string; name: string; mimeType: string; sha256: string }> => {
      const file = input instanceof File ? input : input.file;
      const botId = input instanceof File ? undefined : input.botId;
      const putFetch = input instanceof File ? fetch : (input.uploadFetch ?? fetch);
      const mimeType = file.type || 'application/octet-stream';
      const bytes = await readFileBytes(file);
      const sha256 = await computeSha256Hex(bytes);

      const { data: initiated, response: initResp } = await api.POST(
        '/api/v1/blobs/uploads',
        {
          body: {
            sha256,
            size: bytes.byteLength,
            content_type: mimeType,
            category: 'artifacts',
            ...(botId ? { bot_id: botId } : {}),
          },
          headers: {
            'Idempotency-Key': createIdempotencyKey('blob-init'),
          },
        },
      );
      if (!initResp.ok || !initiated) {
        throw new Error(`Unable to initiate upload for ${file.name} (HTTP ${initResp.status}).`);
      }

      const initBlob = initiated as components['schemas']['Blob'];
      let finalBlob: components['schemas']['Blob'] = initBlob;

      if (!initBlob.exists && initBlob.upload_url) {
        const signedHeaders = initBlob.upload_headers ?? {};
        const hasContentType = Object.keys(signedHeaders).some(
          (k) => k.toLowerCase() === 'content-type',
        );
        const uploadHeaders: Record<string, string> = {
          ...(hasContentType ? {} : { 'Content-Type': mimeType }),
          ...signedHeaders,
        };
        const putResp = await putFetch(initBlob.upload_url, {
          method: initBlob.upload_method || 'PUT',
          headers: uploadHeaders,
          body: file,
          credentials: 'omit',
        });
        if (!putResp.ok) {
          throw new Error(`Unable to upload bytes for ${file.name} (HTTP ${putResp.status}).`);
        }

        const { data: finalized, response: finResp } = await api.POST(
          '/api/v1/blobs/uploads',
          {
            body: {
              sha256,
              size: bytes.byteLength,
              content_type: mimeType,
              finalize: true,
              ...(botId ? { bot_id: botId } : {}),
            },
            headers: {
              'Idempotency-Key': createIdempotencyKey('blob-fin'),
            },
          },
        );
        if (!finResp.ok || !finalized) {
          throw new Error(`Unable to finalize upload for ${file.name} (HTTP ${finResp.status}).`);
        }
        finalBlob = finalized as components['schemas']['Blob'];
      }

      const finalSha = finalBlob.sha256 || sha256;
      return {
        ref: finalSha,
        name: file.name,
        mimeType: finalBlob.content_type || mimeType,
        sha256: finalSha,
      };
    },
  });
}

function parseSseFrame(chunk: string): HugoEvent | null {
  const lines = chunk.split(/\r?\n/);
  let eventName = '';
  let eventId = '';
  const dataLines: string[] = [];

  for (const rawLine of lines) {
    if (rawLine === '' || rawLine.startsWith(':')) {
      continue;
    }
    const colonIdx = rawLine.indexOf(':');
    const field = colonIdx === -1 ? rawLine : rawLine.slice(0, colonIdx);
    let value = colonIdx === -1 ? '' : rawLine.slice(colonIdx + 1);
    if (value.startsWith(' ')) {
      value = value.slice(1);
    }
    if (field === 'event') {
      eventName = value.trim();
    } else if (field === 'id') {
      eventId = value.trim();
    } else if (field === 'data') {
      dataLines.push(value);
    }
  }

  if (dataLines.length === 0) {
    return null;
  }
  const payload = dataLines.join('\n');
  if (payload === '' || payload.trim() === '[DONE]') {
    return null;
  }

  try {
    const parsed = JSON.parse(payload) as Record<string, unknown>;
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return null;
    }
    if (typeof parsed.type === 'string' && parsed.type.trim() !== '') {
      return parsed as unknown as HugoEvent;
    }
    if (eventName !== '') {
      const parsedSeq = eventId !== '' ? Number(eventId) : 0;
      const seq = Number.isFinite(parsedSeq) ? parsedSeq : 0;
      return {
        type: eventName,
        seq,
        data: parsed,
      } as unknown as HugoEvent;
    }
    return null;
  } catch {
    return null;
  }
}

/**
 * Parses Server-Sent Events (`text/event-stream`) from `GET /api/v1/runs/{runId}/events`
 * and invokes `onEvent` for every valid JSON `HugoEvent` frame (supporting `\r\n\r\n` and
 * `\n\n` delimiters, `event:` header fallback, multi-line `data:`, and EOF flush).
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

  const dispatchChunk = (chunk: string) => {
    const event = parseSseFrame(chunk);
    if (event) {
      onEvent(event);
    }
  };

  try {
    while (!signal.aborted) {
      const { done, value } = await reader.read();
      if (done) {
        buffer += decoder.decode();
        break;
      }
      buffer += decoder.decode(value, { stream: true });

      const chunks = buffer.split(/\r?\n\r?\n/);
      buffer = chunks.pop() ?? '';

      for (const chunk of chunks) {
        dispatchChunk(chunk);
      }
    }

    if (!signal.aborted && buffer.trim() !== '') {
      for (const chunk of buffer.split(/\r?\n\r?\n/)) {
        dispatchChunk(chunk);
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
