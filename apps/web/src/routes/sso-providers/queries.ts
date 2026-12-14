import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  createIdempotencyKey,
  useApiClient,
  type ApiClient,
  type components,
} from '../../app/api';

export type OidcProvider = components['schemas']['OidcProvider'];
export type OidcProviderList = components['schemas']['OidcProviderList'];
export type OidcProviderPreset = components['schemas']['OidcProviderPreset'];
export type OidcProviderCreateRequest = components['schemas']['OidcProviderCreateRequest'];
export type OidcProviderUpdateRequest = components['schemas']['OidcProviderUpdateRequest'];
export type OidcProviderTestResult = components['schemas']['OidcProviderTestResult'];
export type OidcProviderActivationResult = components['schemas']['OidcProviderActivationResult'];
export type Problem = components['schemas']['Problem'];

export const OIDC_PRESETS: readonly OidcProviderPreset[] = [
  'custom',
  'okta',
  'entra',
  'google',
  'fake',
] as const;

export const OIDC_PROVIDERS_QUERY_KEY = ['hugo', 'oidc-providers'] as const;

export class SsoProvidersApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly pointer?: string;

  constructor(message: string, status: number, problem?: Partial<Problem>) {
    super(message);
    this.name = 'SsoProvidersApiError';
    this.status = status;
    this.code = problem?.code;
    this.pointer = problem?.pointer;
  }
}

function toApiError(error: unknown, status: number, fallback: string): SsoProvidersApiError {
  if (error && typeof error === 'object') {
    const p = error as Partial<Problem>;
    const detail = typeof p.detail === 'string' && p.detail.trim() ? p.detail.trim() : '';
    const title = typeof p.title === 'string' && p.title.trim() ? p.title.trim() : '';
    const pointerSuffix = p.pointer ? ` (${p.pointer})` : '';
    return new SsoProvidersApiError(`${detail || title || fallback}${pointerSuffix}`, status, p);
  }
  return new SsoProvidersApiError(fallback, status);
}

export function normalizeRedirectUris(raw: unknown): string[] {
  if (Array.isArray(raw)) {
    return raw.filter((v): v is string => typeof v === 'string' && v.trim().length > 0);
  }
  if (typeof raw === 'string' && raw.trim().length > 0) {
    return raw
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter(Boolean);
  }
  return [];
}

export function defaultCallbackUri(): string {
  if (typeof window !== 'undefined' && window.location?.origin) {
    return `${window.location.origin}/api/v1/auth/sso/callback`;
  }
  return 'https://hugo.localtest.me/api/v1/auth/sso/callback';
}

export async function fetchOidcProviders(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<OidcProviderList> {
  const res = await api.GET('/api/v1/oidc-providers', { signal });
  if (res.error || !res.data) {
    throw toApiError(res.error, res.response.status, 'Could not load OIDC providers.');
  }
  return res.data;
}

export function useOidcProvidersQuery(enabled: boolean) {
  const api = useApiClient();
  return useQuery<OidcProviderList>({
    queryKey: OIDC_PROVIDERS_QUERY_KEY,
    enabled,
    queryFn: ({ signal }) => fetchOidcProviders(api, signal),
  });
}

export function useCreateOidcProviderMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<OidcProvider, SsoProvidersApiError, OidcProviderCreateRequest>({
    mutationFn: async (body) => {
      const res = await api.POST('/api/v1/oidc-providers', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('oidc-create') },
        },
        body,
      });
      if (res.error || !res.data) {
        throw toApiError(res.error, res.response.status, 'Could not create OIDC provider.');
      }
      return res.data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: OIDC_PROVIDERS_QUERY_KEY });
    },
  });
}

export function useUpdateOidcProviderMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<
    OidcProvider,
    SsoProvidersApiError,
    { providerId: string; body: OidcProviderUpdateRequest }
  >({
    mutationFn: async ({ providerId, body }) => {
      const res = await api.PATCH('/api/v1/oidc-providers/{providerId}', {
        params: {
          path: { providerId },
          header: { 'Idempotency-Key': createIdempotencyKey('oidc-update') },
        },
        body,
      });
      if (res.error || !res.data) {
        throw toApiError(res.error, res.response.status, 'Could not update OIDC provider.');
      }
      return res.data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: OIDC_PROVIDERS_QUERY_KEY });
    },
  });
}

export function useActivateOidcProviderMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<OidcProviderActivationResult, SsoProvidersApiError, { providerId: string }>({
    mutationFn: async ({ providerId }) => {
      const res = await api.POST('/api/v1/oidc-providers/{providerId}/activate', {
        params: {
          path: { providerId },
          header: { 'Idempotency-Key': createIdempotencyKey('oidc-activate') },
        },
      });
      if (res.error || !res.data) {
        throw toApiError(res.error, res.response.status, 'Could not activate OIDC provider.');
      }
      return res.data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: OIDC_PROVIDERS_QUERY_KEY });
    },
  });
}

export function useTestOidcProviderMutation() {
  const api = useApiClient();

  return useMutation<OidcProviderTestResult, SsoProvidersApiError, { providerId: string }>({
    mutationFn: async ({ providerId }) => {
      const res = await api.POST('/api/v1/oidc-providers/{providerId}:test', {
        params: {
          path: { providerId },
          header: { 'Idempotency-Key': createIdempotencyKey('oidc-test') },
        },
        body: {},
      });
      if (res.error || !res.data) {
        throw toApiError(res.error, res.response.status, 'OIDC discovery probe failed.');
      }
      return res.data;
    },
  });
}
