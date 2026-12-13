import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { ApiClient, EventEnvelopeBase, components } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';

// Already present in origin/main `@hugo/api-client-ts`.
export type StorageTier = components['schemas']['StorageTier'];
export type ResearchBot = components['schemas']['Bot'];

// Local mirrors of CAP-RESEARCH-API OpenAPI/AsyncAPI contracts until
// CAP-RESEARCH-API merges to main and `make gen` regenerates `@hugo/api-client-ts`.
export type ResearchStatus = 'decomposing' | 'gathering' | 'synthesizing' | 'done' | 'failed';
export type ResearchArtifactFormat = 'md' | 'html' | 'pdf';
export type ResearchSourceKind = 'web' | 'mcp' | 'mail' | 'doc' | 'file';
export type ResearchNoteConfidence = 'high' | 'medium' | 'low';

export interface ResearchContradiction {
  topic: string;
  claim_a: string;
  source_a: string;
  claim_b: string;
  source_b: string;
  resolution?: string;
}

export interface GathererSource {
  id: string;
  bundle_id: string;
  source_kind: ResearchSourceKind;
  uri: string;
  title?: string;
  snapshot_blob_sha?: string;
  content_hash?: string;
  tainted: boolean;
  fetched_at: string;
}

export interface GathererNote {
  id: string;
  bundle_id: string;
  source_id?: string;
  sub_question_idx: number;
  claim: string;
  excerpt: string;
  confidence: ResearchNoteConfidence;
  created_at: string;
}

export interface ResearchBundle {
  id: string;
  bot_id: string;
  conversation_id?: string;
  run_id?: string;
  title: string;
  query: string;
  status: ResearchStatus;
  sub_questions: string[];
  contradictions: ResearchContradiction[];
  artifact_blob_sha?: string;
  artifact_format: ResearchArtifactFormat;
  storage_tier: StorageTier;
  source_count?: number;
  note_count?: number;
  created_at: string;
  updated_at: string;
}

export interface ResearchBundleDetail extends ResearchBundle {
  dispatch_mode?: 'forwarded' | 'queued' | 'local';
  export_url?: string;
  export_expires_at?: string;
  sources: GathererSource[];
  notes: GathererNote[];
}

export interface ResearchBundleList {
  items: ResearchBundle[];
  next_cursor?: string;
}

export interface CreateResearchBundleRequest {
  bot_id: string;
  title: string;
  query: string;
  conversation_id?: string;
  run_id?: string;
  device_id?: string;
  sub_questions?: string[];
  artifact_format?: ResearchArtifactFormat;
  storage_tier?: StorageTier;
}

export interface ResearchBundleUpdatedEvent extends EventEnvelopeBase {
  readonly type: 'research.bundle.updated';
  data: {
    bundle_id: string;
    status: ResearchStatus;
    sources_count: number;
    notes_count: number;
    sub_questions_done: number;
    sub_questions_total: number;
    artifact_format: ResearchArtifactFormat;
    artifact_blob_sha?: string;
    contradictions_count?: number;
    error?: string;
    storage_tier?: 'cloud' | 'host';
    title?: string;
  };
}

interface RawFetchResult<T> {
  data?: T;
  error?: unknown;
  response: Response;
}

interface ResearchRawClient {
  GET<T>(
    path: string,
    init?: {
      params?: {
        path?: Record<string, string>;
        query?: Record<string, string | number | boolean | undefined>;
        header?: Record<string, string>;
      };
      parseAs?: 'json' | 'text' | 'blob' | 'arrayBuffer' | 'stream';
      signal?: AbortSignal;
    },
  ): Promise<RawFetchResult<T>>;
  POST<T>(
    path: string,
    init?: {
      params?: {
        path?: Record<string, string>;
        header?: Record<string, string>;
      };
      body?: unknown;
    },
  ): Promise<RawFetchResult<T>>;
  DELETE<T>(
    path: string,
    init?: {
      params?: {
        path?: Record<string, string>;
        header?: Record<string, string>;
      };
    },
  ): Promise<RawFetchResult<T>>;
}

function asRawClient(client: ApiClient): ResearchRawClient {
  return client as unknown as ResearchRawClient;
}

export const researchKeys = {
  all: ['research'] as const,
  bots: () => [...researchKeys.all, 'bots'] as const,
  lists: () => [...researchKeys.all, 'bundles'] as const,
  list: (filters: ResearchListFilters) => [...researchKeys.lists(), filters] as const,
  details: () => [...researchKeys.all, 'detail'] as const,
  detail: (id: string) => [...researchKeys.details(), id] as const,
};

export interface ResearchListFilters {
  botId?: string;
  status?: ResearchStatus;
}

export interface ResearchExportOutcome {
  bundleId: string;
  format: ResearchArtifactFormat;
  filename: string;
  contentType: string;
  sha256?: string;
  blob: Blob;
  previewText?: string;
}

function readProblemMessage(error: unknown, fallback: string): string {
  if (typeof error === 'string' && error.trim() !== '') {
    try {
      const parsed: unknown = JSON.parse(error);
      const fromParsed = readProblemMessage(parsed, '');
      if (fromParsed !== '') {
        return fromParsed;
      }
    } catch {
      return error.trim();
    }
  }
  if (error && typeof error === 'object') {
    const rec = error as Record<string, unknown>;
    if (typeof rec.detail === 'string' && rec.detail.trim() !== '') {
      return rec.detail.trim();
    }
    if (typeof rec.title === 'string' && rec.title.trim() !== '') {
      return rec.title.trim();
    }
    if (typeof rec.message === 'string' && rec.message.trim() !== '') {
      return rec.message.trim();
    }
  }
  return fallback;
}

function defaultContentTypeForFormat(format: ResearchArtifactFormat): string {
  switch (format) {
    case 'md':
      return 'text/markdown;charset=utf-8';
    case 'html':
      return 'text/html;charset=utf-8';
    case 'pdf':
      return 'application/pdf';
    default: {
      const _exhaustive: never = format;
      return _exhaustive;
    }
  }
}

/**
 * Triggers a browser file download from an in-memory Blob returned by
 * `GET /api/v1/research/bundles/{id}/export`.
 */
export function triggerResearchDownload(outcome: ResearchExportOutcome): boolean {
  if (typeof document === 'undefined' || !document.body) {
    return false;
  }
  if (
    typeof URL !== 'undefined' &&
    typeof URL.createObjectURL === 'function'
  ) {
    const objectUrl = URL.createObjectURL(outcome.blob);
    const anchor = document.createElement('a');
    anchor.href = objectUrl;
    anchor.download = outcome.filename;
    anchor.style.display = 'none';
    document.body.appendChild(anchor);
    anchor.click();
    anchor.remove();
    if (typeof URL.revokeObjectURL === 'function') {
      setTimeout(() => URL.revokeObjectURL(objectUrl), 0);
    }
    return true;
  }
  return false;
}

export async function fetchResearchBots(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<ResearchBot[]> {
  const { data, error, response } = await client.GET('/api/v1/bots', {
    params: {
      query: { limit: 100 },
    },
    signal,
  });

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to load workspace bots (HTTP ${response.status}).`),
    );
  }
  return data.items;
}

export async function fetchResearchBundles(
  client: ApiClient,
  filters: ResearchListFilters,
  signal?: AbortSignal,
): Promise<ResearchBundleList> {
  const { data, error, response } = await asRawClient(client).GET<ResearchBundleList>(
    '/api/v1/research/bundles',
    {
      params: {
        query: {
          ...(filters.botId ? { bot_id: filters.botId } : {}),
          ...(filters.status ? { status: filters.status } : {}),
        },
      },
      signal,
    },
  );

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to load research bundles (HTTP ${response.status}).`),
    );
  }
  return data;
}

export async function fetchResearchBundleDetail(
  client: ApiClient,
  id: string,
  signal?: AbortSignal,
): Promise<ResearchBundleDetail> {
  const { data, error, response } = await asRawClient(client).GET<ResearchBundleDetail>(
    '/api/v1/research/bundles/{id}',
    {
      params: { path: { id } },
      signal,
    },
  );

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to load research bundle (HTTP ${response.status}).`),
    );
  }
  return data;
}

export async function createResearchBundleRequest(
  client: ApiClient,
  body: CreateResearchBundleRequest,
): Promise<ResearchBundleDetail> {
  const { data, error, response } = await asRawClient(client).POST<ResearchBundleDetail>(
    '/api/v1/research/bundles',
    {
      params: {
        header: {
          'Idempotency-Key': createIdempotencyKey('research-create'),
        },
      },
      body,
    },
  );

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to start research bundle (HTTP ${response.status}).`),
    );
  }
  return data;
}

export async function cancelResearchBundleRequest(
  client: ApiClient,
  id: string,
): Promise<ResearchBundle> {
  const { data, error, response } = await asRawClient(client).DELETE<ResearchBundle>(
    '/api/v1/research/bundles/{id}',
    {
      params: {
        path: { id },
        header: {
          'Idempotency-Key': createIdempotencyKey('research-cancel'),
        },
      },
    },
  );

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to cancel research bundle (HTTP ${response.status}).`),
    );
  }
  return data;
}

function parseFilenameFromDisposition(
  headerValue: string | null,
  bundleId: string,
  format: ResearchArtifactFormat,
): string {
  if (headerValue) {
    const match = /filename="?([^";\r\n]+)"?/i.exec(headerValue);
    if (match?.[1]) {
      return match[1];
    }
  }
  return `research-${bundleId}.${format}`;
}

export async function exportResearchArtifactRequest(
  client: ApiClient,
  bundleId: string,
  format: ResearchArtifactFormat,
): Promise<ResearchExportOutcome> {
  const { response, data, error } = await asRawClient(client).GET<Blob>(
    '/api/v1/research/bundles/{id}/export',
    {
      params: {
        path: { id: bundleId },
        query: { format },
      },
      parseAs: 'blob',
    },
  );

  const contentType =
    response.headers.get('content-type') || defaultContentTypeForFormat(format);
  const filename = parseFilenameFromDisposition(
    response.headers.get('content-disposition'),
    bundleId,
    format,
  );

  if (!response.ok) {
    throw new Error(
      readProblemMessage(
        error,
        `Failed to export ${format.toUpperCase()} artifact (HTTP ${response.status}).`,
      ),
    );
  }

  const sha256 = response.headers.get('x-hugo-artifact-sha256') ?? undefined;
  const blob =
    typeof Blob !== 'undefined' && data instanceof Blob
      ? data
      : new Blob([typeof data === 'string' ? data : ''], { type: contentType });

  let previewText: string | undefined;
  if (format === 'md' || format === 'html') {
    previewText = await blob.slice(0, 600).text();
  }

  return {
    bundleId,
    format,
    filename,
    contentType,
    sha256,
    blob,
    previewText,
  };
}

/**
 * Pure reducer folding live AsyncAPI `research.bundle.updated` events into
 * cached bundle summaries and the active bundle detail view.
 */
export function applyResearchBundleUpdatedEvent(
  list: ResearchBundleList | undefined,
  detail: ResearchBundleDetail | undefined,
  event: ResearchBundleUpdatedEvent,
): {
  list: ResearchBundleList | undefined;
  detail: ResearchBundleDetail | undefined;
} {
  const payload = event.data;
  const nextList: ResearchBundleList | undefined = list
    ? {
        ...list,
        items: list.items.map((item) =>
          item.id === payload.bundle_id
            ? {
                ...item,
                status: payload.status,
                source_count: payload.sources_count,
                note_count: payload.notes_count,
                artifact_format: payload.artifact_format,
                artifact_blob_sha: payload.artifact_blob_sha ?? item.artifact_blob_sha,
                storage_tier: payload.storage_tier ?? item.storage_tier,
                title: payload.title ?? item.title,
                updated_at: event.at,
              }
            : item,
        ),
      }
    : undefined;

  const nextDetail: ResearchBundleDetail | undefined =
    detail && detail.id === payload.bundle_id
      ? {
          ...detail,
          status: payload.status,
          source_count: payload.sources_count,
          note_count: payload.notes_count,
          artifact_format: payload.artifact_format,
          artifact_blob_sha: payload.artifact_blob_sha ?? detail.artifact_blob_sha,
          storage_tier: payload.storage_tier ?? detail.storage_tier,
          title: payload.title ?? detail.title,
          updated_at: event.at,
        }
      : detail;

  return { list: nextList, detail: nextDetail };
}

export function useResearchBotsQuery(enabled = true) {
  const client = useApiClient();
  return useQuery({
    queryKey: researchKeys.bots(),
    queryFn: ({ signal }) => fetchResearchBots(client, signal),
    enabled,
  });
}

export function useResearchBundlesQuery(filters: ResearchListFilters, enabled = true) {
  const client = useApiClient();
  return useQuery({
    queryKey: researchKeys.list(filters),
    queryFn: ({ signal }) => fetchResearchBundles(client, filters, signal),
    enabled,
  });
}

export function useResearchBundleDetailQuery(id: string | null, enabled = true) {
  const client = useApiClient();
  return useQuery({
    queryKey: researchKeys.detail(id ?? ''),
    queryFn: ({ signal }) => fetchResearchBundleDetail(client, id!, signal),
    enabled: enabled && Boolean(id),
  });
}

export function useCreateResearchBundleMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: CreateResearchBundleRequest) =>
      createResearchBundleRequest(client, body),
    onSuccess: (created) => {
      queryClient.setQueryData(researchKeys.detail(created.id), created);
      void queryClient.invalidateQueries({ queryKey: researchKeys.lists() });
    },
  });
}

export function useCancelResearchBundleMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => cancelResearchBundleRequest(client, id),
    onSuccess: (updated) => {
      queryClient.setQueryData<ResearchBundleDetail | undefined>(
        researchKeys.detail(updated.id),
        (prev) =>
          prev
            ? {
                ...prev,
                status: updated.status,
                updated_at: updated.updated_at,
              }
            : undefined,
      );
      void queryClient.invalidateQueries({ queryKey: researchKeys.lists() });
    },
  });
}

export function useExportResearchArtifactMutation() {
  const client = useApiClient();
  return useMutation({
    mutationFn: ({
      bundleId,
      format,
    }: {
      bundleId: string;
      format: ResearchArtifactFormat;
    }) => exportResearchArtifactRequest(client, bundleId, format),
  });
}
