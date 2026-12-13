import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { ApiClient, components } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';

export type StorageSummary = components['schemas']['StorageSummary'];
export type StorageObject = components['schemas']['StorageObject'];
export type StorageObjectList = components['schemas']['StorageObjectList'];
export type StorageCategory = components['schemas']['StorageCategory'];
export type StorageCategoryUsage = components['schemas']['StorageCategoryUsage'];
export type StorageTier = components['schemas']['StorageTier'];
export type StoragePolicy = components['schemas']['StoragePolicy'];
export type PutStoragePolicyRequest = components['schemas']['PutStoragePolicyRequest'];
export type ClearLocalCacheRequest = components['schemas']['ClearLocalCacheRequest'];
export type ClearLocalCacheResult = components['schemas']['ClearLocalCacheResult'];

export const MANAGED_CACHE_CATEGORIES: readonly StorageCategory[] = [
  'artifacts',
  'recordings',
  'browser_cache',
  'skill_venvs',
  'offline_db',
  'logs_temp',
] as const;

export const storageKeys = {
  all: ['storage'] as const,
  summary: (deviceId?: string) => [...storageKeys.all, 'summary', deviceId ?? 'default'] as const,
  objects: (filters: StorageObjectsFilters) => [...storageKeys.all, 'objects', filters] as const,
};

export interface StorageObjectsFilters {
  deviceId?: string;
  category?: StorageCategory;
  tier?: StorageTier;
  pinned?: boolean;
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
  }
  return fallback;
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) {
    return '0 B';
  }
  const units = ['B', 'KB', 'MB', 'GB', 'TB'] as const;
  let value = bytes;
  let idx = 0;
  while (value >= 1024 && idx < units.length - 1) {
    value /= 1024;
    idx += 1;
  }
  return `${value >= 10 || idx === 0 ? value.toFixed(0) : value.toFixed(1)} ${units[idx]}`;
}

export async function fetchStorageSummary(
  client: ApiClient,
  deviceId?: string,
  signal?: AbortSignal,
): Promise<StorageSummary> {
  const { data, error, response } = await client.GET('/api/v1/storage/summary', {
    params: {
      query: deviceId ? { device_id: deviceId } : {},
    },
    signal,
  });

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to load storage summary (HTTP ${response.status}).`),
    );
  }
  return data;
}

export async function fetchStorageObjects(
  client: ApiClient,
  filters: StorageObjectsFilters,
  signal?: AbortSignal,
): Promise<StorageObjectList> {
  const { data, error, response } = await client.GET('/api/v1/storage/objects', {
    params: {
      query: {
        ...(filters.deviceId ? { device_id: filters.deviceId } : {}),
        ...(filters.category ? { category: filters.category } : {}),
        ...(filters.tier ? { tier: filters.tier } : {}),
        ...(filters.pinned !== undefined ? { pinned: filters.pinned } : {}),
      },
    },
    signal,
  });

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to load storage objects (HTTP ${response.status}).`),
    );
  }
  return data;
}

export async function putStoragePolicyRequest(
  client: ApiClient,
  body: PutStoragePolicyRequest,
): Promise<StoragePolicy> {
  const { data, error, response } = await client.PUT('/api/v1/storage/policy', {
    params: {
      header: {
        'Idempotency-Key': createIdempotencyKey('storage-policy'),
      },
    },
    body: {
      ...body,
      eviction_policy: 'lru_unpinned',
      protect_auth_profiles: true,
    },
  });

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to save storage policy (HTTP ${response.status}).`),
    );
  }
  return data;
}

export async function toggleStorageObjectPinRequest(
  client: ApiClient,
  sha: string,
  pin: boolean,
  deviceId?: string,
): Promise<StorageObject> {
  const body = deviceId ? { device_id: deviceId } : {};
  const result = pin
    ? await client.POST('/api/v1/storage/objects/{sha}/pin', {
        params: {
          path: { sha },
          header: { 'Idempotency-Key': createIdempotencyKey('storage-pin') },
        },
        body,
      })
    : await client.POST('/api/v1/storage/objects/{sha}/unpin', {
        params: {
          path: { sha },
          header: { 'Idempotency-Key': createIdempotencyKey('storage-unpin') },
        },
        body,
      });

  if (!result.response.ok || !result.data) {
    throw new Error(
      readProblemMessage(
        result.error,
        `Failed to ${pin ? 'pin' : 'unpin'} storage object (HTTP ${result.response.status}).`,
      ),
    );
  }
  return result.data;
}

export async function clearLocalCacheRequest(
  client: ApiClient,
  body: ClearLocalCacheRequest,
): Promise<ClearLocalCacheResult> {
  const { data, error, response } = await client.POST('/api/v1/storage/cache/clear', {
    params: {
      header: {
        'Idempotency-Key': createIdempotencyKey('storage-clear'),
      },
    },
    body,
  });

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to clear local cache (HTTP ${response.status}).`),
    );
  }
  return data;
}

export function useStorageSummaryQuery(deviceId?: string, enabled = true) {
  const client = useApiClient();
  return useQuery({
    queryKey: storageKeys.summary(deviceId),
    queryFn: ({ signal }) => fetchStorageSummary(client, deviceId, signal),
    enabled,
  });
}

export function useStorageObjectsQuery(filters: StorageObjectsFilters, enabled = true) {
  const client = useApiClient();
  return useQuery({
    queryKey: storageKeys.objects(filters),
    queryFn: ({ signal }) => fetchStorageObjects(client, filters, signal),
    enabled,
  });
}

export function usePutStoragePolicyMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: PutStoragePolicyRequest) => putStoragePolicyRequest(client, body),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: storageKeys.all });
    },
  });
}

export function useToggleStoragePinMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({
      sha,
      pin,
      deviceId,
    }: {
      sha: string;
      pin: boolean;
      deviceId?: string;
    }) => toggleStorageObjectPinRequest(client, sha, pin, deviceId),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: storageKeys.all });
    },
  });
}

export function useClearLocalCacheMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: ClearLocalCacheRequest) => clearLocalCacheRequest(client, body),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: storageKeys.all });
    },
  });
}
