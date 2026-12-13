import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  createIdempotencyKey,
  useApiClient,
  type ApiClient,
  type components,
  type operations,
} from '../../app/api';
import { useAuth } from '../../app/auth';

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

const REGISTRY_PAGE_LIMIT = 200;
const MAX_REGISTRY_PAGES = 100;

export function publisherScopeKey(
  accountId: string | undefined,
  userId: string | undefined,
): string {
  // GET /api/v1/registry/publishers/me resolves strictly from the caller's account.
  return accountId?.trim() || userId?.trim() || 'anonymous';
}

export function publisherQueryKey(
  accountId: string | undefined,
  userId: string | undefined,
) {
  return ['hugo', 'publisher', 'me', publisherScopeKey(accountId, userId)] as const;
}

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

async function fetchAllPublisherPlugins(
  api: ApiClient,
  namespace: string,
  signal?: AbortSignal,
): Promise<RegistryPlugin[]> {
  const all: RegistryPlugin[] = [];
  const seenCursors = new Set<string>();
  let cursor: string | undefined;

  for (let page = 0; page < MAX_REGISTRY_PAGES; page += 1) {
    const pluginsRes = await api.GET('/api/v1/registry/plugins', {
      params: {
        query: {
          publisher: namespace,
          limit: REGISTRY_PAGE_LIMIT,
          ...(cursor ? { cursor } : {}),
        },
      },
      signal,
    });
    if (pluginsRes.error || !pluginsRes.data) {
      throw toApiError(
        pluginsRes.error,
        pluginsRes.response.status,
        'Could not load published plugins.',
      );
    }
    all.push(...(pluginsRes.data.items ?? []));
    const nextCursor = pluginsRes.data.next_cursor?.trim();
    if (!nextCursor || seenCursors.has(nextCursor)) {
      break;
    }
    seenCursors.add(nextCursor);
    cursor = nextCursor;
  }

  return all;
}

interface ParsedSemver {
  major: number;
  minor: number;
  patch: number;
  prerelease: string[];
}

const SEMVER_RE = /^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$/;
const NUMERIC_ID_RE = /^\d+$/;

function parseSemver(raw: string | undefined): ParsedSemver | null {
  if (!raw) {
    return null;
  }
  const match = SEMVER_RE.exec(raw.trim());
  if (!match) {
    return null;
  }
  return {
    major: Number(match[1]),
    minor: Number(match[2]),
    patch: Number(match[3]),
    prerelease: match[4] ? match[4].split('.') : [],
  };
}

function comparePrereleaseAsc(a: string[], b: string[]): number {
  if (a.length === 0 && b.length === 0) return 0;
  // Per SemVer 2.0.0: a release version has higher precedence than a pre-release.
  if (a.length === 0) return 1;
  if (b.length === 0) return -1;

  const len = Math.max(a.length, b.length);
  for (let i = 0; i < len; i += 1) {
    const idA = a[i];
    const idB = b[i];
    if (idA === undefined) return -1;
    if (idB === undefined) return 1;
    if (idA === idB) continue;

    const numA = NUMERIC_ID_RE.test(idA);
    const numB = NUMERIC_ID_RE.test(idB);
    if (numA && numB) {
      const diff = Number(idA) - Number(idB);
      if (diff !== 0) return diff;
    } else if (numA) {
      return -1;
    } else if (numB) {
      return 1;
    } else {
      return idA < idB ? -1 : 1;
    }
  }
  return 0;
}

/**
 * Sorts plugin versions in SemVer descending order (e.g. `2.0.0`, `2.0.0-alpha.1`,
 * `1.10.0`, `1.9.0`), with `published_at` descending as tie-breaker.
 * Required because the backend pages versions in lexicographic string order where
 * `1.10.0` precedes `1.9.0`.
 */
export function comparePluginVersionsDesc(a: RegistryPlugin, b: RegistryPlugin): number {
  const semA = parseSemver(a.version);
  const semB = parseSemver(b.version);

  if (semA && semB) {
    if (semA.major !== semB.major) return semB.major - semA.major;
    if (semA.minor !== semB.minor) return semB.minor - semA.minor;
    if (semA.patch !== semB.patch) return semB.patch - semA.patch;
    const preCmp = comparePrereleaseAsc(semB.prerelease, semA.prerelease);
    if (preCmp !== 0) return preCmp;
  } else if (semA && !semB) {
    return -1;
  } else if (!semA && semB) {
    return 1;
  }

  const timeA = a.published_at ? Date.parse(a.published_at) : Number.NaN;
  const timeB = b.published_at ? Date.parse(b.published_at) : Number.NaN;
  if (Number.isFinite(timeA) && Number.isFinite(timeB) && timeA !== timeB) {
    return timeB - timeA;
  }

  const vA = a.version ?? '';
  const vB = b.version ?? '';
  if (vA === vB) return 0;
  return vB < vA ? -1 : 1;
}

async function fetchAllPluginVersions(
  api: ApiClient,
  name: string,
  signal?: AbortSignal,
): Promise<RegistryPlugin[]> {
  const all: RegistryPlugin[] = [];
  const seenCursors = new Set<string>();
  let cursor: string | undefined;

  for (let page = 0; page < MAX_REGISTRY_PAGES; page += 1) {
    const verRes = await api.GET('/api/v1/registry/plugins/{name}/versions', {
      params: {
        path: { name },
        query: {
          include_revoked: true,
          limit: REGISTRY_PAGE_LIMIT,
          ...(cursor ? { cursor } : {}),
        },
      },
      signal,
    });
    // A 404 means the plugin was removed between the plugins list and versions lookup.
    if (verRes.response.status === 404) {
      break;
    }
    if (verRes.error || !verRes.data) {
      throw toApiError(
        verRes.error,
        verRes.response.status,
        `Could not load versions for plugin "${name}".`,
      );
    }
    all.push(...(verRes.data.items ?? []));
    const nextCursor = verRes.data.next_cursor?.trim();
    if (!nextCursor || seenCursors.has(nextCursor)) {
      break;
    }
    seenCursors.add(nextCursor);
    cursor = nextCursor;
  }

  all.sort(comparePluginVersionsDesc);
  return all;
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

  const plugins = await fetchAllPublisherPlugins(api, namespace, signal);

  const versionsByPlugin: Record<string, RegistryPlugin[]> = {};
  await Promise.all(
    plugins.map(async (plugin) => {
      const name = plugin.name;
      if (!name) {
        return;
      }
      versionsByPlugin[name] = await fetchAllPluginVersions(api, name, signal);
    }),
  );

  return { publisher, plugins, versionsByPlugin };
}

export function usePublisherWorkspaceQuery(enabled: boolean) {
  const api = useApiClient();
  const auth = useAuth();
  const queryKey = publisherQueryKey(auth.user?.accountId, auth.user?.id);
  return useQuery<PublisherWorkspaceData>({
    queryKey,
    enabled: enabled && Boolean(auth.user),
    queryFn: ({ signal }) => fetchPublisherWorkspace(api, signal),
  });
}

export function useClaimPublisherMutation() {
  const api = useApiClient();
  const auth = useAuth();
  const queryClient = useQueryClient();
  const queryKey = publisherQueryKey(auth.user?.accountId, auth.user?.id);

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
      await queryClient.invalidateQueries({ queryKey });
    },
  });
}

export function useAddPublisherKeyMutation() {
  const api = useApiClient();
  const auth = useAuth();
  const queryClient = useQueryClient();
  const queryKey = publisherQueryKey(auth.user?.accountId, auth.user?.id);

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
      await queryClient.invalidateQueries({ queryKey });
    },
  });
}

export function usePublishPluginMutation() {
  const api = useApiClient();
  const auth = useAuth();
  const queryClient = useQueryClient();
  const queryKey = publisherQueryKey(auth.user?.accountId, auth.user?.id);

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
      await queryClient.invalidateQueries({ queryKey });
    },
  });
}

export function useRevokeVersionMutation() {
  const api = useApiClient();
  const auth = useAuth();
  const queryClient = useQueryClient();
  const queryKey = publisherQueryKey(auth.user?.accountId, auth.user?.id);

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
      await queryClient.invalidateQueries({ queryKey });
    },
  });
}
