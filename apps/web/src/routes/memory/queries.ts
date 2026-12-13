import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { ApiClient, components } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';

export type Bot = components['schemas']['Bot'];
export type MemoryFile = components['schemas']['MemoryFile'];
export type MemoryJournalEntry = components['schemas']['MemoryJournalEntry'];
export type KnowledgeEntry = components['schemas']['KnowledgeEntry'];
export type KnowledgeLayer = components['schemas']['KnowledgeLayer'];
export type KnowledgeRevision = components['schemas']['KnowledgeRevision'];
export type PutKnowledgeEntryRequest = components['schemas']['PutKnowledgeEntryRequest'];
export type UndoKnowledgeEntryRequest = components['schemas']['UndoKnowledgeEntryRequest'];
export type Problem = components['schemas']['Problem'];

export class MemoryApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly detail?: string;
  readonly pointer?: string;

  constructor(
    message: string,
    status: number,
    code?: string,
    detail?: string,
    pointer?: string,
  ) {
    super(message);
    this.name = 'MemoryApiError';
    this.status = status;
    this.code = code;
    this.detail = detail;
    this.pointer = pointer;
  }
}

function toApiError(status: number, errorBody: unknown, fallback: string): MemoryApiError {
  if (errorBody && typeof errorBody === 'object') {
    const prob = errorBody as Partial<Problem>;
    const detail = typeof prob.detail === 'string' && prob.detail.trim() !== '' ? prob.detail : undefined;
    const title = typeof prob.title === 'string' && prob.title.trim() !== '' ? prob.title : undefined;
    const code = typeof prob.code === 'string' && prob.code.trim() !== '' ? prob.code : undefined;
    const pointer =
      typeof prob.pointer === 'string' && prob.pointer.trim() !== '' ? prob.pointer : undefined;
    return new MemoryApiError(detail ?? title ?? fallback, status, code, detail, pointer);
  }
  return new MemoryApiError(`${fallback} (HTTP ${status})`, status);
}

export const botQueryKey = (botId: string) => ['memory', 'bot', botId] as const;
export const memoryFilesQueryKey = (botId: string) => ['memory', 'files', botId] as const;
export const memoryFileQueryKey = (botId: string, path: string) =>
  ['memory', 'file', botId, path] as const;
export const memoryJournalQueryKey = (botId: string, path?: string) =>
  ['memory', 'journal', botId, path ?? 'all'] as const;
export const knowledgeListQueryKey = (layer: KnowledgeLayer, scopeId?: string) =>
  ['memory', 'knowledge', layer, scopeId ?? 'all'] as const;
export const knowledgeRevisionsQueryKey = (entryId: string) =>
  ['memory', 'knowledge-revisions', entryId] as const;

export async function fetchBot(
  client: ApiClient,
  botId: string,
  signal?: AbortSignal,
): Promise<Bot | null> {
  const { data, response } = await client.GET('/api/v1/bots/{botId}', {
    params: { path: { botId } },
    signal,
  });
  if (response.status === 403 || response.status === 404) {
    return null;
  }
  if (response.status !== 200 || !data) {
    return null;
  }
  return data;
}

export async function fetchMemoryFiles(
  client: ApiClient,
  botId: string,
  signal?: AbortSignal,
): Promise<MemoryFile[]> {
  const { data, error, response } = await client.GET('/api/v1/bots/{botId}/memory', {
    params: { path: { botId } },
    signal,
  });
  if (response.status !== 200 || !data) {
    throw toApiError(response.status, error, 'Failed to load memory files');
  }
  return Array.isArray(data.items) ? data.items : [];
}

export function isSharedMemoryPath(path: string | undefined): boolean {
  return path === 'shared/MEMORY.md' || Boolean(path && path.startsWith('shared/'));
}

export async function fetchMemoryFile(
  client: ApiClient,
  botId: string,
  path: string,
  signal?: AbortSignal,
  allowMissingStub = false,
): Promise<MemoryFile> {
  if (isSharedMemoryPath(path)) {
    const { data, error, response } = await client.GET('/api/v1/memory/shared', { signal });
    if (response.status !== 200 || !data) {
      throw toApiError(response.status, error, 'Failed to load shared memory');
    }
    return data;
  }
  // Omit ?path= for MEMORY.md so the backend returns 200 {rev:0} when uncreated while still returning 404 for unknown/cross-tenant bots.
  const { data, error, response } = await client.GET('/api/v1/bots/{botId}/memory/file', {
    params: {
      path: { botId },
      query: path === 'MEMORY.md' ? undefined : { path },
    },
    signal,
  });
  if (response.status === 404 && allowMissingStub && path !== 'MEMORY.md') {
    return {
      bot_id: botId,
      path,
      content: '',
      rev: 0,
      updated_at: '',
    };
  }
  if (response.status !== 200 || !data) {
    throw toApiError(response.status, error, `Failed to read ${path}`);
  }
  return data;
}

export async function fetchMemoryJournal(
  client: ApiClient,
  botId: string,
  path?: string,
  signal?: AbortSignal,
): Promise<MemoryJournalEntry[]> {
  if (isSharedMemoryPath(path)) {
    return [];
  }
  const { data, response } = await client.GET('/api/v1/bots/{botId}/memory/journal', {
    params: {
      path: { botId },
      query: path ? { path } : undefined,
    },
    signal,
  });
  if (response.status === 403 || response.status === 404) {
    return [];
  }
  if (response.status !== 200 || !data) {
    return [];
  }
  return Array.isArray(data.items) ? data.items : [];
}

export async function fetchKnowledgeEntries(
  client: ApiClient,
  layer: KnowledgeLayer,
  scopeId?: string,
  signal?: AbortSignal,
): Promise<KnowledgeEntry[]> {
  const { data, error, response } = await client.GET('/api/v1/knowledge', {
    params: {
      query: {
        layer,
        ...(scopeId ? { scope_id: scopeId } : {}),
      },
    },
    signal,
  });
  if (response.status === 403 || response.status === 404) {
    return [];
  }
  if (response.status !== 200 || !data) {
    throw toApiError(response.status, error, `Failed to load ${layer} entries`);
  }
  return Array.isArray(data.items) ? data.items : [];
}

export async function fetchKnowledgeRevisions(
  client: ApiClient,
  entryId: string,
  signal?: AbortSignal,
): Promise<KnowledgeRevision[]> {
  const { data, response } = await client.GET('/api/v1/knowledge/{entryId}/revisions', {
    params: { path: { entryId } },
    signal,
  });
  if (response.status !== 200 || !data) {
    return [];
  }
  return Array.isArray(data.items) ? data.items : [];
}

export function useBotQuery(botId: string, enabled = true) {
  const client = useApiClient();
  return useQuery<Bot | null, MemoryApiError>({
    queryKey: botQueryKey(botId),
    queryFn: ({ signal }) => fetchBot(client, botId, signal),
    enabled,
  });
}

export function useMemoryFilesQuery(botId: string, enabled = true) {
  const client = useApiClient();
  return useQuery<MemoryFile[], MemoryApiError>({
    queryKey: memoryFilesQueryKey(botId),
    queryFn: ({ signal }) => fetchMemoryFiles(client, botId, signal),
    enabled,
  });
}

export function useMemoryFileQuery(
  botId: string,
  path: string,
  enabled = true,
  allowMissingStub = false,
) {
  const client = useApiClient();
  return useQuery<MemoryFile, MemoryApiError>({
    queryKey: memoryFileQueryKey(botId, path),
    queryFn: ({ signal }) => fetchMemoryFile(client, botId, path, signal, allowMissingStub),
    enabled,
  });
}

export function useMemoryJournalQuery(botId: string, path?: string, enabled = true) {
  const client = useApiClient();
  return useQuery<MemoryJournalEntry[], MemoryApiError>({
    queryKey: memoryJournalQueryKey(botId, path),
    queryFn: ({ signal }) => fetchMemoryJournal(client, botId, path, signal),
    enabled: enabled && !isSharedMemoryPath(path),
  });
}

export function useKnowledgeEntriesQuery(
  layer: KnowledgeLayer,
  scopeId?: string,
  enabled = true,
) {
  const client = useApiClient();
  return useQuery<KnowledgeEntry[], MemoryApiError>({
    queryKey: knowledgeListQueryKey(layer, scopeId),
    queryFn: ({ signal }) => fetchKnowledgeEntries(client, layer, scopeId, signal),
    enabled,
  });
}

export function useKnowledgeRevisionsQuery(entryId: string | null, enabled = true) {
  const client = useApiClient();
  return useQuery<KnowledgeRevision[], MemoryApiError>({
    queryKey: knowledgeRevisionsQueryKey(entryId ?? 'none'),
    queryFn: ({ signal }) => fetchKnowledgeRevisions(client, entryId!, signal),
    enabled: enabled && Boolean(entryId),
  });
}

export function useSaveMemoryFileMutation(botId: string) {
  const client = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<
    MemoryFile,
    MemoryApiError,
    { path: string; content: string; base_rev: number }
  >({
    mutationFn: async ({ path, content, base_rev }) => {
      if (path === 'shared/MEMORY.md') {
        const { data, error, response } = await client.PUT('/api/v1/memory/shared', {
          params: {
            header: { 'Idempotency-Key': createIdempotencyKey('memory-shared-save') },
          },
          body: { content, base_rev },
        });
        if (response.status !== 200 || !data) {
          throw toApiError(response.status, error, 'Failed to save shared memory');
        }
        return data;
      }

      const { data, error, response } = await client.PUT('/api/v1/bots/{botId}/memory/file', {
        params: {
          path: { botId },
          header: { 'Idempotency-Key': createIdempotencyKey('memory-save') },
        },
        body: { path, content, base_rev },
      });
      if (response.status !== 200 || !data) {
        throw toApiError(response.status, error, 'Failed to save memory file');
      }
      return data;
    },
    onSuccess: (saved) => {
      queryClient.setQueryData(memoryFileQueryKey(botId, saved.path), saved);
      void queryClient.invalidateQueries({ queryKey: memoryFilesQueryKey(botId) });
      void queryClient.invalidateQueries({ queryKey: memoryJournalQueryKey(botId, saved.path) });
    },
  });
}

export function useUndoMemoryMutation(botId: string) {
  const client = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<MemoryFile, MemoryApiError, { journal_id: string; path: string }>({
    mutationFn: async ({ journal_id }) => {
      const { data, error, response } = await client.POST('/api/v1/bots/{botId}/memory/undo', {
        params: {
          path: { botId },
          header: { 'Idempotency-Key': createIdempotencyKey('memory-undo') },
        },
        body: { journal_id },
      });
      if (response.status !== 200 || !data) {
        throw toApiError(response.status, error, 'Failed to undo memory change');
      }
      return data;
    },
    onSuccess: (restored, vars) => {
      queryClient.setQueryData(memoryFileQueryKey(botId, restored.path || vars.path), restored);
      void queryClient.invalidateQueries({ queryKey: memoryFilesQueryKey(botId) });
      void queryClient.invalidateQueries({ queryKey: memoryJournalQueryKey(botId, vars.path) });
    },
  });
}

export function useToggleBotMemoryMutation(botId: string) {
  const client = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<Bot, MemoryApiError, boolean>({
    mutationFn: async (memory_on) => {
      const { data, error, response } = await client.PATCH('/api/v1/bots/{botId}', {
        params: {
          path: { botId },
          header: { 'Idempotency-Key': createIdempotencyKey('memory-toggle') },
        },
        body: { memory_on },
      });
      if (response.status !== 200 || !data) {
        throw toApiError(response.status, error, 'Failed to update memory switch');
      }
      return data;
    },
    onSuccess: (updatedBot) => {
      queryClient.setQueryData(botQueryKey(botId), updatedBot);
    },
  });
}

export function usePutKnowledgeEntryMutation(layer: KnowledgeLayer, scopeId?: string) {
  const client = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<KnowledgeEntry, MemoryApiError, PutKnowledgeEntryRequest>({
    mutationFn: async (body) => {
      const { data, error, response } = await client.PUT('/api/v1/knowledge', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('knowledge-save') },
        },
        body,
      });
      if (response.status !== 200 || !data) {
        throw toApiError(response.status, error, 'Failed to save knowledge entry');
      }
      return data;
    },
    onSuccess: (saved) => {
      void queryClient.invalidateQueries({ queryKey: knowledgeListQueryKey(layer, scopeId) });
      void queryClient.invalidateQueries({ queryKey: knowledgeRevisionsQueryKey(saved.id) });
    },
  });
}

export function useUndoKnowledgeEntryMutation(layer: KnowledgeLayer, scopeId?: string) {
  const client = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<
    KnowledgeEntry,
    MemoryApiError,
    { entryId: string; body: UndoKnowledgeEntryRequest }
  >({
    mutationFn: async ({ entryId, body }) => {
      const { data, error, response } = await client.POST('/api/v1/knowledge/{entryId}/undo', {
        params: {
          path: { entryId },
          header: { 'Idempotency-Key': createIdempotencyKey('knowledge-undo') },
        },
        body,
      });
      if (response.status !== 200 || !data) {
        throw toApiError(response.status, error, 'Failed to undo knowledge revision');
      }
      return data;
    },
    onSuccess: (restored) => {
      void queryClient.invalidateQueries({ queryKey: knowledgeListQueryKey(layer, scopeId) });
      void queryClient.invalidateQueries({ queryKey: knowledgeRevisionsQueryKey(restored.id) });
    },
  });
}
