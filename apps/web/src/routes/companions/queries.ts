import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { ApiClient, components } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';

export type Computer = components['schemas']['Computer'];
export type Entitlements = components['schemas']['Entitlements'];
export type Problem = components['schemas']['Problem'];

export type CompanionRole = 'primary' | 'additional' | 'own_provider' | 'byok_companion';

export interface CreateCompanionInput {
  name: string;
  provider: 'e2b' | 'fly' | 'docker';
  size: 'small' | 'standard' | 'large';
  region: string;
  always_on: boolean;
  role?: CompanionRole;
}

export class CompanionApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly detail?: string;

  constructor(message: string, status: number, code?: string, detail?: string) {
    super(message);
    this.name = 'CompanionApiError';
    this.status = status;
    this.code = code;
    this.detail = detail;
  }
}

function toApiError(status: number, errorBody: unknown, fallback: string): CompanionApiError {
  if (errorBody && typeof errorBody === 'object') {
    const prob = errorBody as Partial<Problem>;
    const detail = typeof prob.detail === 'string' && prob.detail.trim() !== '' ? prob.detail : undefined;
    const title = typeof prob.title === 'string' && prob.title.trim() !== '' ? prob.title : undefined;
    const code = typeof prob.code === 'string' && prob.code.trim() !== '' ? prob.code : undefined;
    return new CompanionApiError(detail ?? title ?? fallback, status, code, detail);
  }
  return new CompanionApiError(`${fallback} (HTTP ${status})`, status);
}

export function isPlanLimitError(error: unknown): boolean {
  if (!(error instanceof CompanionApiError)) {
    return false;
  }
  if (error.status === 402) {
    return true;
  }
  if (error.status === 403 || error.status === 409) {
    const hay = `${error.code ?? ''} ${error.detail ?? ''} ${error.message}`.toLowerCase();
    return (
      hay.includes('limit') ||
      hay.includes('quota') ||
      hay.includes('entitlement') ||
      hay.includes('plan')
    );
  }
  return false;
}

export const COMPANIONS_QUERY_KEY = ['companions', 'list'] as const;
export const ENTITLEMENTS_QUERY_KEY = ['entitlements'] as const;

export async function fetchComputers(client: ApiClient, signal?: AbortSignal): Promise<Computer[]> {
  const { data, error, response } = await client.GET('/api/v1/computers', { signal });
  if (response.status !== 200 || !data) {
    throw toApiError(response.status, error, 'Failed to load companions');
  }
  return Array.isArray(data.items) ? data.items : [];
}

export async function fetchEntitlements(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<Entitlements | null> {
  const { data, error, response } = await client.GET('/api/v1/entitlements', { signal });
  if (response.status === 403 || response.status === 404) {
    return null;
  }
  if (response.status !== 200 || !data) {
    throw toApiError(response.status, error, 'Failed to load plan entitlements');
  }
  return data;
}

export function useComputersQuery(enabled = true) {
  const client = useApiClient();
  return useQuery<Computer[], CompanionApiError>({
    queryKey: COMPANIONS_QUERY_KEY,
    queryFn: ({ signal }) => fetchComputers(client, signal),
    enabled,
  });
}

export function useEntitlementsQuery(enabled = true) {
  const client = useApiClient();
  return useQuery<Entitlements | null, CompanionApiError>({
    queryKey: ENTITLEMENTS_QUERY_KEY,
    queryFn: ({ signal }) => fetchEntitlements(client, signal),
    enabled,
  });
}

export function useCreateCompanionMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<Computer, CompanionApiError, CreateCompanionInput>({
    mutationFn: async (input) => {
      const { data, error, response } = await client.POST('/api/v1/computers', {
        params: {
          header: {
            'Idempotency-Key': createIdempotencyKey('companion-create'),
          },
        },
        body: {
          name: input.name.trim(),
          provider: input.provider,
          size: input.size,
          region: input.region,
          always_on: input.always_on,
          role: input.role ?? 'additional',
        },
      });
      if ((response.status !== 200 && response.status !== 201 && response.status !== 202) || !data) {
        throw toApiError(response.status, error, 'Failed to create companion');
      }
      return data;
    },
    onSuccess: (created) => {
      queryClient.setQueryData<Computer[]>(COMPANIONS_QUERY_KEY, (prev) => {
        const list = prev ?? [];
        const exists = created.id !== undefined && list.some((item) => item.id === created.id);
        return exists
          ? list.map((item) => (item.id === created.id ? created : item))
          : [created, ...list];
      });
      void queryClient.invalidateQueries({ queryKey: COMPANIONS_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: ENTITLEMENTS_QUERY_KEY });
    },
  });
}

export function useWakeCompanionMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<Computer, CompanionApiError, string>({
    mutationFn: async (computerId) => {
      const { data, error, response } = await client.POST('/api/v1/computers/{computerId}/wake', {
        params: {
          path: { computerId },
          header: {
            'Idempotency-Key': createIdempotencyKey('companion-wake'),
          },
        },
        body: {},
      });
      if ((response.status !== 200 && response.status !== 202) || !data) {
        throw toApiError(response.status, error, 'Failed to wake companion');
      }
      return data;
    },
    onSuccess: (updated) => {
      queryClient.setQueryData<Computer[]>(COMPANIONS_QUERY_KEY, (prev) =>
        (prev ?? []).map((item) => (item.id === updated.id ? updated : item)),
      );
      void queryClient.invalidateQueries({ queryKey: COMPANIONS_QUERY_KEY });
    },
  });
}

export function useSleepCompanionMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<Computer, CompanionApiError, string>({
    mutationFn: async (computerId) => {
      const { data, error, response } = await client.POST('/api/v1/computers/{computerId}/sleep', {
        params: {
          path: { computerId },
          header: {
            'Idempotency-Key': createIdempotencyKey('companion-sleep'),
          },
        },
        body: {},
      });
      if ((response.status !== 200 && response.status !== 202) || !data) {
        throw toApiError(response.status, error, 'Failed to sleep companion');
      }
      return data;
    },
    onSuccess: (updated) => {
      queryClient.setQueryData<Computer[]>(COMPANIONS_QUERY_KEY, (prev) =>
        (prev ?? []).map((item) => (item.id === updated.id ? updated : item)),
      );
      void queryClient.invalidateQueries({ queryKey: COMPANIONS_QUERY_KEY });
    },
  });
}

export function useDeleteCompanionMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<string, CompanionApiError, string>({
    mutationFn: async (computerId) => {
      const { error, response } = await client.DELETE('/api/v1/computers/{computerId}', {
        params: {
          path: { computerId },
          header: {
            'Idempotency-Key': createIdempotencyKey('companion-destroy'),
          },
        },
      });
      if (response.status !== 204 && response.status !== 200) {
        throw toApiError(response.status, error, 'Failed to destroy companion');
      }
      return computerId;
    },
    onSuccess: (removedId) => {
      queryClient.setQueryData<Computer[]>(COMPANIONS_QUERY_KEY, (prev) =>
        (prev ?? []).filter((item) => item.id !== removedId),
      );
      void queryClient.invalidateQueries({ queryKey: COMPANIONS_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: ENTITLEMENTS_QUERY_KEY });
    },
  });
}
