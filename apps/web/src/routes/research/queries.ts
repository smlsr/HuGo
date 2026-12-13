import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type {
  ApiClient,
  ResearchBundleUpdatedEvent,
  components,
} from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';

export type ResearchBundle = components['schemas']['ResearchBundle'];
export type ResearchBundleDetail = components['schemas']['ResearchBundleDetail'];
export type ResearchBundleList = components['schemas']['ResearchBundleList'];
export type CreateResearchBundleRequest = components['schemas']['CreateResearchBundleRequest'];
export type ResearchStatus = components['schemas']['ResearchStatus'];
export type ResearchArtifactFormat = components['schemas']['ResearchArtifactFormat'];
export type ResearchSourceKind = components['schemas']['ResearchSourceKind'];
export type ResearchNoteConfidence = components['schemas']['ResearchNoteConfidence'];
export type GathererSource = components['schemas']['GathererSource'];
export type GathererNote = components['schemas']['GathererNote'];
export type ResearchContradiction = components['schemas']['ResearchContradiction'];
export type StorageTier = components['schemas']['StorageTier'];

export const researchKeys = {
  all: ['research'] as const,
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
  sha256?: string;
  redirectUrl?: string;
  previewText?: string;
}

function readProblemMessage(error: unknown, fallback: string): string {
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

export async function fetchResearchBundles(
  client: ApiClient,
  filters: ResearchListFilters,
  signal?: AbortSignal,
): Promise<ResearchBundleList> {
  const { data, error, response } = await client.GET('/api/v1/research/bundles', {
    params: {
      query: {
        ...(filters.botId ? { bot_id: filters.botId } : {}),
        ...(filters.status ? { status: filters.status } : {}),
      },
    },
    signal,
  });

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
  const { data, error, response } = await client.GET('/api/v1/research/bundles/{id}', {
    params: { path: { id } },
    signal,
  });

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
  const { data, error, response } = await client.POST('/api/v1/research/bundles', {
    params: {
      header: {
        'Idempotency-Key': createIdempotencyKey('research-create'),
      },
    },
    body,
  });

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
  const { data, error, response } = await client.DELETE('/api/v1/research/bundles/{id}', {
    params: {
      path: { id },
      header: {
        'Idempotency-Key': createIdempotencyKey('research-cancel'),
      },
    },
  });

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
  const result = await client.GET('/api/v1/research/bundles/{id}/export', {
    params: {
      path: { id: bundleId },
      query: { format },
    },
    parseAs: format === 'pdf' ? 'blob' : 'text',
  });

  const { response, data, error } = result;
  if (response.status === 302) {
    const redirectUrl = response.headers.get('location') ?? undefined;
    return {
      bundleId,
      format,
      filename: `research-${bundleId}.${format}`,
      redirectUrl,
    };
  }

  if (!response.ok) {
    throw new Error(
      readProblemMessage(error, `Failed to export ${format.toUpperCase()} artifact (HTTP ${response.status}).`),
    );
  }

  const filename = parseFilenameFromDisposition(
    response.headers.get('content-disposition'),
    bundleId,
    format,
  );
  const sha256 = response.headers.get('x-hugo-artifact-sha256') ?? undefined;
  const previewText = typeof data === 'string' ? data.slice(0, 600) : undefined;

  return {
    bundleId,
    format,
    filename,
    sha256,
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
