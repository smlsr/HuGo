import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  createIdempotencyKey,
  useApiClient,
  type ApiClient,
  type components,
  type operations,
} from '../../app/api';

export type RegistryPlugin = components['schemas']['RegistryPlugin'];
export type PublisherKeyInfo = components['schemas']['PublisherKeyInfo'];
export type RegistryVersionSummary = components['schemas']['RegistryVersionSummary'];
export type RegistryListing = components['schemas']['RegistryListing'];
export type Problem = components['schemas']['Problem'];

export type ClaimPublisherBody =
  operations['claimPublisher']['requestBody']['content']['application/json'];
export type AddPublisherKeyBody =
  operations['addPublisherKey']['requestBody']['content']['application/json'];
export type PublishPluginBody =
  operations['publishPlugin']['requestBody']['content']['application/json'];
export type RevokeVersionBody =
  operations['revokeRegistryVersion']['requestBody']['content']['application/json'];

export const REGISTRY_LISTINGS: readonly RegistryListing[] = [
  'community',
  'private',
  'first_party',
  'featured',
] as const;

export const PUBLISHER_QUERY_KEY = ['hugo', 'publisher', 'me'] as const;

export class PublisherApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly pointer?: string;

  constructor(message: string, status: number, problem?: Partial<Problem>) {
    super(message);
    this.name = 'PublisherApiError';
    this.status = status;
    this.code = problem?.code;
    this.pointer = problem?.pointer;
  }
}

function toApiError(error: unknown, status: number, fallback: string): PublisherApiError {
  if (error && typeof error === 'object') {
    const p = error as Partial<Problem>;
    const detail = typeof p.detail === 'string' && p.detail.trim() ? p.detail.trim() : '';
    const title = typeof p.title === 'string' && p.title.trim() ? p.title.trim() : '';
    const pointerSuffix = p.pointer ? ` (${p.pointer})` : '';
    return new PublisherApiError(`${detail || title || fallback}${pointerSuffix}`, status, p);
  }
  return new PublisherApiError(fallback, status);
}

export interface PublisherWorkspaceData {
  publisher: RegistryPlugin | null;
  plugins: RegistryPlugin[];
  versionsByPlugin: Record<string, RegistryPlugin[]>;
}

export async function fetchPublisherWorkspace(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<PublisherWorkspaceData> {
  const meRes = await api.GET('/api/v1/registry/publishers/me', { signal });
  if (meRes.response.status === 404) {
    return { publisher: null, plugins: [], versionsByPlugin: {} };
  }
  if (meRes.error || !meRes.data) {
    throw toApiError(meRes.error, meRes.response.status, 'Could not load publisher profile.');
  }

  const publisher = meRes.data;
  const namespace = publisher.namespace;
  if (!namespace) {
    return { publisher, plugins: [], versionsByPlugin: {} };
  }

  const pluginsRes = await api.GET('/api/v1/registry/plugins', {
    params: { query: { publisher: namespace } },
    signal,
  });
  const plugins = pluginsRes.data?.items ?? [];

  const versionsByPlugin: Record<string, RegistryPlugin[]> = {};
  await Promise.all(
    plugins.map(async (plugin) => {
      const name = plugin.name;
      if (!name) {
        return;
      }
      const verRes = await api.GET('/api/v1/registry/plugins/{name}/versions', {
        params: { path: { name }, query: { include_revoked: true } },
        signal,
      });
      if (verRes.data?.items) {
        versionsByPlugin[name] = verRes.data.items;
      }
    }),
  );

  return { publisher, plugins, versionsByPlugin };
}

export function usePublisherWorkspaceQuery(enabled: boolean) {
  const api = useApiClient();
  return useQuery<PublisherWorkspaceData>({
    queryKey: PUBLISHER_QUERY_KEY,
    enabled,
    queryFn: ({ signal }) => fetchPublisherWorkspace(api, signal),
  });
}

export function useClaimPublisherMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<RegistryPlugin, PublisherApiError, ClaimPublisherBody>({
    mutationFn: async (body) => {
      const res = await api.POST('/api/v1/registry/publishers', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('publisher-claim') },
        },
        body,
      });
      if (res.error || !res.data) {
        throw toApiError(res.error, res.response.status, 'Could not claim publisher namespace.');
      }
      return res.data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: PUBLISHER_QUERY_KEY });
    },
  });
}

export function useAddPublisherKeyMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<
    RegistryPlugin,
    PublisherApiError,
    { publisherId: string; body: AddPublisherKeyBody }
  >({
    mutationFn: async ({ publisherId, body }) => {
      const res = await api.POST('/api/v1/registry/publishers/{publisherId}/keys', {
        params: {
          path: { publisherId },
          header: { 'Idempotency-Key': createIdempotencyKey('publisher-key') },
        },
        body,
      });
      if (res.error || !res.data) {
        throw toApiError(res.error, res.response.status, 'Could not add signing key.');
      }
      return res.data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: PUBLISHER_QUERY_KEY });
    },
  });
}

export function usePublishPluginMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<RegistryPlugin, PublisherApiError, PublishPluginBody>({
    mutationFn: async (body) => {
      const res = await api.POST('/api/v1/registry/publish', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('publish-plugin') },
        },
        body,
      });
      if (res.error || !res.data) {
        throw toApiError(res.error, res.response.status, 'Could not publish plugin release.');
      }
      return res.data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: PUBLISHER_QUERY_KEY });
    },
  });
}

export function useRevokeVersionMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<
    RegistryPlugin,
    PublisherApiError,
    { name: string; version: string; body: RevokeVersionBody }
  >({
    mutationFn: async ({ name, version, body }) => {
      const res = await api.POST('/api/v1/registry/plugins/{name}/versions/{version}/revoke', {
        params: {
          path: { name, version },
          header: { 'Idempotency-Key': createIdempotencyKey('version-revoke') },
        },
        body,
      });
      if (res.error || !res.data) {
        throw toApiError(res.error, res.response.status, 'Could not revoke plugin version.');
      }
      return res.data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: PUBLISHER_QUERY_KEY });
    },
  });
}
