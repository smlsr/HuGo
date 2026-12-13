import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';

export type PluginInstall = components['schemas']['PluginInstall'];
export type RegistryPlugin = components['schemas']['RegistryPlugin'];
export type RegistryVersionSummary = components['schemas']['RegistryVersionSummary'];
export type RegistryListing = components['schemas']['RegistryListing'];

export interface PluginApiError extends Error {
  status?: number;
  code?: string;
  offline?: boolean;
}

export function createPluginApiError(
  error: unknown,
  status: number | undefined,
  fallbackMessage: string,
): PluginApiError {
  const errRecord =
    error !== null && typeof error === 'object' && !Array.isArray(error)
      ? (error as Record<string, unknown>)
      : null;

  const detail =
    typeof errRecord?.detail === 'string' && errRecord.detail.trim() !== ''
      ? errRecord.detail.trim()
      : typeof errRecord?.title === 'string' && errRecord.title.trim() !== ''
        ? errRecord.title.trim()
        : fallbackMessage;

  const code =
    typeof errRecord?.code === 'string' && errRecord.code.trim() !== ''
      ? errRecord.code.trim()
      : undefined;

  const err = new Error(detail) as PluginApiError;
  err.status = status;
  err.code = code;
  err.offline = status === 503 && code === 'bot_offline';
  return err;
}

export function isPluginOfflineError(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false;
  const rec = error as { offline?: boolean; status?: number; code?: string; name?: string };
  if (rec.offline === true) return true;
  if (rec.status === 503 && rec.code === 'bot_offline') return true;
  if (rec.name === 'TypeError' && typeof navigator !== 'undefined' && !navigator.onLine) {
    return true;
  }
  return false;
}

export const pluginQueryKeys = {
  installed: ['plugins', 'installed'] as const,
  installedDetail: (name: string) => ['plugins', 'installed', name] as const,
  registry: (q: string, listing?: RegistryListing) =>
    ['plugins', 'registry', q, listing ?? 'all'] as const,
  registryDetail: (name: string) => ['plugins', 'registry-detail', name] as const,
  registryVersions: (name: string) => ['plugins', 'registry-versions', name] as const,
};

export function useInstalledPluginsQuery() {
  const api = useApiClient();
  return useQuery({
    queryKey: pluginQueryKeys.installed,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/plugins', { signal });
      if (!response.ok || !data) {
        throw createPluginApiError(
          error,
          response.status,
          `Unable to load installed plugins (HTTP ${response.status}).`,
        );
      }
      return data.items;
    },
  });
}

export function useSearchRegistryQuery(q: string, listing?: RegistryListing) {
  const api = useApiClient();
  return useQuery({
    queryKey: pluginQueryKeys.registry(q, listing),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/registry/plugins', {
        params: {
          query: {
            ...(q.trim() ? { q: q.trim() } : {}),
            ...(listing ? { listing } : {}),
          },
        },
        signal,
      });
      if (!response.ok || !data) {
        throw createPluginApiError(
          error,
          response.status,
          `Unable to search plugin registry (HTTP ${response.status}).`,
        );
      }
      return data.items;
    },
  });
}

export function useRegistryPluginDetailQuery(name: string | undefined) {
  const api = useApiClient();
  return useQuery({
    queryKey: pluginQueryKeys.registryDetail(name ?? ''),
    enabled: Boolean(name),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/registry/plugins/{name}', {
        params: { path: { name: name! } },
        signal,
      });
      if (response.status === 404) {
        return null;
      }
      if (!response.ok || !data) {
        throw createPluginApiError(
          error,
          response.status,
          `Unable to load registry plugin details (HTTP ${response.status}).`,
        );
      }
      return data as RegistryPlugin;
    },
  });
}

export function useRegistryVersionsQuery(name: string | undefined, enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: pluginQueryKeys.registryVersions(name ?? ''),
    enabled: enabled && Boolean(name),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/registry/plugins/{name}/versions', {
        params: { path: { name: name! } },
        signal,
      });
      if (response.status === 404) {
        return [] as RegistryVersionSummary[];
      }
      if (!response.ok || !data) {
        throw createPluginApiError(
          error,
          response.status,
          `Unable to load registry versions (HTTP ${response.status}).`,
        );
      }
      return data.items as RegistryVersionSummary[];
    },
  });
}

export function useInstallPluginMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: Record<string, unknown>) => {
      const { data, error, response } = await api.POST('/api/v1/plugins/install', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('plugin-install') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createPluginApiError(
          error,
          response.status,
          `Unable to install plugin (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: pluginQueryKeys.installed });
    },
  });
}

export function useUpdatePluginMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ name, body }: { name: string; body: Record<string, unknown> }) => {
      const { data, error, response } = await api.POST('/api/v1/plugins/{name}/update', {
        params: {
          path: { name },
          header: { 'Idempotency-Key': createIdempotencyKey('plugin-update') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createPluginApiError(
          error,
          response.status,
          `Unable to update plugin "${name}" (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: pluginQueryKeys.installed });
    },
  });
}

export function useUninstallPluginMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (name: string) => {
      const { error, response } = await api.DELETE('/api/v1/plugins/{name}', {
        params: {
          path: { name },
          header: { 'Idempotency-Key': createIdempotencyKey('plugin-remove') },
        },
      });
      if (!response.ok) {
        throw createPluginApiError(
          error,
          response.status,
          `Unable to remove plugin "${name}" (HTTP ${response.status}).`,
        );
      }
      return name;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: pluginQueryKeys.installed });
    },
  });
}
