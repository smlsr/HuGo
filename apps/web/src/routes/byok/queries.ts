import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { useApiClient } from '../../app/api';

export type ByokProvider = components['schemas']['ByokProvider'];
export type UserByokKey = components['schemas']['UserByokKey'];
export type UserByokKeyList = components['schemas']['UserByokKeyList'];
export type UserByokModel = components['schemas']['UserByokModel'];
export type UserByokModelList = components['schemas']['UserByokModelList'];
export type AvailableModelsResponse = components['schemas']['AvailableModelsResponse'];
export type TieredSelectableModel = components['schemas']['TieredSelectableModel'];
export type CreateByokKeyRequest = components['schemas']['CreateByokKeyRequest'];
export type RotateByokKeyRequest = components['schemas']['RotateByokKeyRequest'];
export type CreateUserByokModelRequest = components['schemas']['CreateUserByokModelRequest'];
export type UpdateUserByokModelRequest = components['schemas']['UpdateUserByokModelRequest'];

export const MY_BYOK_KEYS_QUERY_KEY = ['me', 'byok', 'keys'] as const;
export const MY_BYOK_MODELS_QUERY_KEY = ['me', 'byok', 'models'] as const;
export const MY_AVAILABLE_MODELS_QUERY_KEY = ['me', 'available-models'] as const;

export function extractApiError(error: unknown, fallback: string): string {
  if (error && typeof error === 'object') {
    const rec = error as Record<string, unknown>;
    if (typeof rec.detail === 'string' && rec.detail.trim()) {
      return rec.detail;
    }
    if (typeof rec.title === 'string' && rec.title.trim()) {
      return rec.title;
    }
  }
  if (error instanceof Error && error.message) {
    return error.message;
  }
  return fallback;
}

export function useMyByokKeysQuery(enabled: boolean) {
  const api = useApiClient();
  return useQuery({
    queryKey: MY_BYOK_KEYS_QUERY_KEY,
    enabled,
    queryFn: async (): Promise<UserByokKeyList> => {
      const { data, error, response } = await api.GET('/api/v1/me/byok/keys');
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to load personal BYOK keys.'));
      }
      return data;
    },
  });
}

export function useMyByokModelsQuery(enabled: boolean) {
  const api = useApiClient();
  return useQuery({
    queryKey: MY_BYOK_MODELS_QUERY_KEY,
    enabled,
    queryFn: async (): Promise<UserByokModelList> => {
      const { data, error, response } = await api.GET('/api/v1/me/byok/models');
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to load personal BYOK models.'));
      }
      return data;
    },
  });
}

export function useMyAvailableModelsQuery(enabled: boolean) {
  const api = useApiClient();
  return useQuery({
    queryKey: MY_AVAILABLE_MODELS_QUERY_KEY,
    enabled,
    queryFn: async (): Promise<AvailableModelsResponse> => {
      const { data, error, response } = await api.GET('/api/v1/me/available-models');
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to load available bot models.'));
      }
      return data;
    },
  });
}

export function useCreateMyByokKeyMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: CreateByokKeyRequest): Promise<UserByokKey> => {
      const { data, error, response } = await api.POST('/api/v1/me/byok/keys', {
        body,
      });
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to save personal BYOK key.'));
      }
      return data;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: MY_BYOK_KEYS_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: MY_AVAILABLE_MODELS_QUERY_KEY });
    },
  });
}

export function useRotateMyByokKeyMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (vars: {
      keyId: string;
      body: RotateByokKeyRequest;
    }): Promise<UserByokKey> => {
      const { data, error, response } = await api.POST('/api/v1/me/byok/keys/{keyId}/rotate', {
        params: { path: { keyId: vars.keyId } },
        body: vars.body,
      });
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to rotate personal BYOK key.'));
      }
      return data;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: MY_BYOK_KEYS_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: MY_AVAILABLE_MODELS_QUERY_KEY });
    },
  });
}

export function useRevokeMyByokKeyMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (keyId: string): Promise<UserByokKey> => {
      const { data, error, response } = await api.DELETE('/api/v1/me/byok/keys/{keyId}', {
        params: { path: { keyId } },
      });
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to revoke personal BYOK key.'));
      }
      return data;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: MY_BYOK_KEYS_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: MY_BYOK_MODELS_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: MY_AVAILABLE_MODELS_QUERY_KEY });
    },
  });
}

export function useCreateMyByokModelMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: CreateUserByokModelRequest): Promise<UserByokModel> => {
      const { data, error, response } = await api.POST('/api/v1/me/byok/models', {
        body,
      });
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to add personal BYOK model.'));
      }
      return data;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: MY_BYOK_MODELS_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: MY_AVAILABLE_MODELS_QUERY_KEY });
    },
  });
}

export function useUpdateMyByokModelMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (vars: {
      modelId: string;
      body: UpdateUserByokModelRequest;
    }): Promise<UserByokModel> => {
      const { data, error, response } = await api.PATCH('/api/v1/me/byok/models/{modelId}', {
        params: { path: { modelId: vars.modelId } },
        body: vars.body,
      });
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to update personal BYOK model.'));
      }
      return data;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: MY_BYOK_MODELS_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: MY_AVAILABLE_MODELS_QUERY_KEY });
    },
  });
}

export function useDeleteMyByokModelMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (modelId: string): Promise<void> => {
      const { error, response } = await api.DELETE('/api/v1/me/byok/models/{modelId}', {
        params: { path: { modelId } },
      });
      if (error || !response.ok) {
        throw new Error(extractApiError(error, 'Unable to remove personal BYOK model.'));
      }
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: MY_BYOK_MODELS_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: MY_AVAILABLE_MODELS_QUERY_KEY });
    },
  });
}
