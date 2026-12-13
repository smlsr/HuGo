import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { ApiClient, components } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';

export type InferenceModel = components['schemas']['InferenceModel'];
export type Balance = components['schemas']['Balance'];
export type ApiKey = components['schemas']['ApiKey'];
export type ApiKeyCreated = components['schemas']['ApiKeyCreated'];
export type CreateApiKeyRequest = components['schemas']['CreateApiKeyRequest'];
export type Credential = components['schemas']['Credential'];
export type CreateCredentialRequest = components['schemas']['CreateCredentialRequest'];
export type RotateCredentialRequest = components['schemas']['RotateCredentialRequest'];
export type Problem = components['schemas']['Problem'];

export type EngineProviderId = 'anthropic' | 'openai' | 'google' | 'xai' | 'compat';
export type GoogleEngineMode = 'google_vertex' | 'google_ai_studio';

export interface ConnectEngineInput {
  provider: EngineProviderId;
  apiKey: string;
  baseUrl?: string;
  googleMode?: GoogleEngineMode;
  existingCredential?: Pick<Credential, 'id' | 'version'>;
}

export class ModelsApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly detail?: string;

  constructor(message: string, status: number, code?: string, detail?: string) {
    super(message);
    this.name = 'ModelsApiError';
    this.status = status;
    this.code = code;
    this.detail = detail;
  }
}

function toApiError(status: number, errorBody: unknown, fallback: string): ModelsApiError {
  if (errorBody && typeof errorBody === 'object') {
    const prob = errorBody as Partial<Problem>;
    const detail = typeof prob.detail === 'string' && prob.detail.trim() !== '' ? prob.detail : undefined;
    const title = typeof prob.title === 'string' && prob.title.trim() !== '' ? prob.title : undefined;
    const code = typeof prob.code === 'string' && prob.code.trim() !== '' ? prob.code : undefined;
    return new ModelsApiError(detail ?? title ?? fallback, status, code, detail);
  }
  return new ModelsApiError(`${fallback} (HTTP ${status})`, status);
}

export const INFERENCE_MODELS_QUERY_KEY = ['models', 'inference-list'] as const;
export const BILLING_BALANCE_QUERY_KEY = ['models', 'balance'] as const;
export const API_KEYS_QUERY_KEY = ['models', 'api-keys'] as const;
export const ENGINE_CREDENTIALS_QUERY_KEY = ['models', 'engine-credentials'] as const;

export async function fetchInferenceModels(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<InferenceModel[]> {
  const { data, error, response } = await client.GET('/api/v1/inference/models', { signal });
  if (response.status !== 200 || !data) {
    throw toApiError(response.status, error, 'Failed to load model catalog');
  }
  return Array.isArray(data.items) ? data.items : [];
}

export async function fetchBillingBalance(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<Balance | null> {
  const { data, response } = await client.GET('/api/v1/billing/balance', { signal });
  if (response.status === 403 || response.status === 404) {
    return null;
  }
  if (response.status !== 200 || !data) {
    return null;
  }
  return data;
}

export async function fetchApiKeys(client: ApiClient, signal?: AbortSignal): Promise<ApiKey[]> {
  const { data, error, response } = await client.GET('/api/v1/api-keys', { signal });
  if (response.status !== 200 || !data) {
    throw toApiError(response.status, error, 'Failed to load API keys');
  }
  return Array.isArray(data.items) ? data.items : [];
}

export async function fetchEngineCredentials(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<Credential[]> {
  const all: Credential[] = [];
  let cursor: string | undefined;
  const maxPages = 20;

  for (let page = 0; page < maxPages; page += 1) {
    const { data, error, response } = await client.GET('/api/v1/credentials', {
      params: {
        query: {
          scope: 'account',
          kind: 'api_token',
          limit: 200,
          ...(cursor ? { cursor } : {}),
        },
      },
      signal,
    });
    if (response.status !== 200 || !data) {
      throw toApiError(response.status, error, 'Failed to load provider credentials');
    }
    const items = Array.isArray(data.items) ? data.items : [];
    all.push(...items);
    const nextCursor =
      typeof data.next_cursor === 'string' && data.next_cursor.trim() !== ''
        ? data.next_cursor.trim()
        : undefined;
    if (!nextCursor || nextCursor === cursor || items.length === 0) {
      break;
    }
    cursor = nextCursor;
  }

  return all;
}

export function useInferenceModelsQuery(enabled = true) {
  const client = useApiClient();
  return useQuery<InferenceModel[], ModelsApiError>({
    queryKey: INFERENCE_MODELS_QUERY_KEY,
    queryFn: ({ signal }) => fetchInferenceModels(client, signal),
    enabled,
  });
}

export function useBillingBalanceQuery(enabled = true) {
  const client = useApiClient();
  return useQuery<Balance | null, ModelsApiError>({
    queryKey: BILLING_BALANCE_QUERY_KEY,
    queryFn: ({ signal }) => fetchBillingBalance(client, signal),
    enabled,
  });
}

export function useApiKeysQuery(enabled = true) {
  const client = useApiClient();
  return useQuery<ApiKey[], ModelsApiError>({
    queryKey: API_KEYS_QUERY_KEY,
    queryFn: ({ signal }) => fetchApiKeys(client, signal),
    enabled,
  });
}

export interface EngineCredentialsResult {
  items: Credential[];
  fetchGeneration: number;
}

let engineCredentialsFetchSeq = 0;

export function useEngineCredentialsQuery(enabled = true) {
  const client = useApiClient();
  return useQuery<EngineCredentialsResult, ModelsApiError>({
    queryKey: ENGINE_CREDENTIALS_QUERY_KEY,
    queryFn: async ({ signal }) => {
      const items = await fetchEngineCredentials(client, signal);
      engineCredentialsFetchSeq += 1;
      return { items, fetchGeneration: engineCredentialsFetchSeq };
    },
    enabled,
  });
}

export function useConnectEngineMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<Credential, ModelsApiError, ConnectEngineInput>({
    mutationFn: async (input) => {
      const payload: Record<string, string> = {};
      if (input.provider === 'xai') {
        payload.XAI_API_KEY = input.apiKey;
      } else {
        payload.api_key = input.apiKey;
      }
      if (input.baseUrl?.trim()) {
        payload.base_url = input.baseUrl.trim();
      }
      if (input.provider === 'google' && input.googleMode) {
        payload.google_mode = input.googleMode;
      }

      if (input.existingCredential) {
        const rotateBody: RotateCredentialRequest = {
          expected_version: input.existingCredential.version,
          payload,
        };
        const { data, error, response } = await client.POST(
          '/api/v1/credentials/{credentialId}/rotate',
          {
            params: {
              path: { credentialId: input.existingCredential.id },
              header: {
                'Idempotency-Key': createIdempotencyKey(`engine-rotate-${input.provider}`),
              },
            },
            body: rotateBody,
          },
        );
        if (response.status !== 200 || !data) {
          throw toApiError(
            response.status,
            error,
            `Failed to rotate ${input.provider} engine key`,
          );
        }
        return data;
      }

      const body: CreateCredentialRequest = {
        name: `engine:${input.provider}`,
        scope: 'account',
        kind: 'api_token',
        payload,
      };

      const { data, error, response } = await client.POST('/api/v1/credentials', {
        params: {
          header: {
            'Idempotency-Key': createIdempotencyKey(`engine-connect-${input.provider}`),
          },
        },
        body,
      });
      if ((response.status !== 201 && response.status !== 200) || !data) {
        throw toApiError(response.status, error, `Failed to connect ${input.provider} engine`);
      }
      return data;
    },
    onSuccess: (created) => {
      queryClient.setQueryData<EngineCredentialsResult>(ENGINE_CREDENTIALS_QUERY_KEY, (prev) => {
        const list = prev?.items ?? [];
        return {
          items: [created, ...list.filter((c) => c.id !== created.id)],
          fetchGeneration: prev?.fetchGeneration ?? 0,
        };
      });
      void queryClient.invalidateQueries({ queryKey: ENGINE_CREDENTIALS_QUERY_KEY });
    },
    onError: () => {
      void queryClient.invalidateQueries({ queryKey: ENGINE_CREDENTIALS_QUERY_KEY });
    },
  });
}

export function useCreateApiKeyMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<ApiKeyCreated, ModelsApiError, CreateApiKeyRequest>({
    mutationFn: async (body) => {
      const { data, error, response } = await client.POST('/api/v1/api-keys', {
        params: {
          header: {
            'Idempotency-Key': createIdempotencyKey('apikey-create'),
          },
        },
        body,
      });
      if ((response.status !== 200 && response.status !== 201) || !data) {
        throw toApiError(response.status, error, 'Failed to create API key');
      }
      return data;
    },
    onSuccess: (created) => {
      queryClient.setQueryData<ApiKey[]>(API_KEYS_QUERY_KEY, (prev) => {
        const list = prev ?? [];
        const metadataOnly: ApiKey = {
          id: created.id,
          name: created.name,
          scopes: created.scopes,
          created_at: created.created_at,
          last_used_at: created.last_used_at,
          revoked_at: created.revoked_at,
        };
        return [metadataOnly, ...list.filter((k) => k.id !== created.id)];
      });
      void queryClient.invalidateQueries({ queryKey: API_KEYS_QUERY_KEY });
    },
  });
}

export function useRevokeApiKeyMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<string, ModelsApiError, string>({
    mutationFn: async (keyId) => {
      const { error, response } = await client.DELETE('/api/v1/api-keys/{keyId}', {
        params: {
          path: { keyId },
          header: {
            'Idempotency-Key': createIdempotencyKey('apikey-revoke'),
          },
        },
      });
      if (response.status !== 204 && response.status !== 200) {
        throw toApiError(response.status, error, 'Failed to revoke API key');
      }
      return keyId;
    },
    onSuccess: (revokedId) => {
      const revokedAt = new Date().toISOString();
      queryClient.setQueryData<ApiKey[]>(API_KEYS_QUERY_KEY, (prev) =>
        (prev ?? []).map((item) =>
          item.id === revokedId ? { ...item, revoked_at: item.revoked_at ?? revokedAt } : item,
        ),
      );
      void queryClient.invalidateQueries({ queryKey: API_KEYS_QUERY_KEY });
    },
  });
}
