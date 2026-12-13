import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type {
  ApiClient,
  ModelPolicyChangedEvent,
  ModelProfileChangedEvent,
  components,
} from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';

export type ModelProfile = components['schemas']['ModelProfile'];
export type ModelProfileList = components['schemas']['ModelProfileList'];
export type ModelProfileScope = components['schemas']['ModelProfileScope'];
export type ModelReasoningEffort = components['schemas']['ModelReasoningEffort'];
export type ModelLockMode = components['schemas']['ModelLockMode'];
export type ModelCostTier = components['schemas']['ModelCostTier'];
export type ModelRoutingMode = components['schemas']['ModelRoutingMode'];
export type CreateModelProfileRequest = components['schemas']['CreateModelProfileRequest'];
export type UpdateModelProfileRequest = components['schemas']['UpdateModelProfileRequest'];
export type TestModelProfileRequest = components['schemas']['TestModelProfileRequest'];
export type SelectDecision = components['schemas']['SelectDecision'];
export type AccountModelPolicy = components['schemas']['AccountModelPolicy'];
export type AccountModelPolicyBundle = components['schemas']['AccountModelPolicyBundle'];
export type PutAccountModelPolicyRequest = components['schemas']['PutAccountModelPolicyRequest'];
export type EffectiveModelPolicy = components['schemas']['EffectiveModelPolicy'];
export type SelectionCandidate = components['schemas']['SelectionCandidate'];
export type SelectableModelCatalog = components['schemas']['SelectableModelCatalog'];

export type ModelGovernanceLiveEvent = ModelProfileChangedEvent | ModelPolicyChangedEvent;

export class VersionConflictError extends Error {
  readonly status = 409;
  constructor(message: string) {
    super(message);
    this.name = 'VersionConflictError';
  }
}

export const modelProfilesKeys = {
  all: ['model-profiles'] as const,
  list: (scope?: ModelProfileScope) => [...modelProfilesKeys.all, 'list', scope ?? 'all'] as const,
  catalog: () => [...modelProfilesKeys.all, 'catalog'] as const,
  policyBundle: () => [...modelProfilesKeys.all, 'policy-bundle'] as const,
  effectivePolicy: () => [...modelProfilesKeys.all, 'effective-policy'] as const,
};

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

export async function fetchModelProfiles(
  client: ApiClient,
  scope?: ModelProfileScope,
  signal?: AbortSignal,
): Promise<ModelProfileList> {
  const { data, error, response } = await client.GET('/api/v1/model-profiles', {
    params: {
      query: scope ? { scope } : {},
    },
    signal,
  });

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to load model profiles (HTTP ${response.status}).`),
    );
  }
  return data;
}

export async function fetchSelectableModelCatalog(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<SelectableModelCatalog> {
  const { data, error, response } = await client.GET('/api/v1/models/catalog', {
    params: { query: {} },
    signal,
  });

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to load selectable models (HTTP ${response.status}).`),
    );
  }
  return data;
}

export async function fetchAccountModelPolicy(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<AccountModelPolicyBundle> {
  const { data, error, response } = await client.GET('/api/v1/model-policy', {
    signal,
  });

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to load account model policy (HTTP ${response.status}).`),
    );
  }
  return data;
}

export async function fetchEffectiveModelPolicy(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<EffectiveModelPolicy> {
  const { data, error, response } = await client.GET('/api/v1/model-policy/effective', {
    params: { query: {} },
    signal,
  });

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to load effective model policy (HTTP ${response.status}).`),
    );
  }
  return data;
}

export async function createModelProfileRequest(
  client: ApiClient,
  body: CreateModelProfileRequest,
): Promise<ModelProfile> {
  const { data, error, response } = await client.POST('/api/v1/model-profiles', {
    params: {
      header: {
        'Idempotency-Key': createIdempotencyKey('mdl-profile-create'),
      },
    },
    body,
  });

  if (response.status === 409) {
    throw new VersionConflictError(
      readProblemMessage(error, 'A profile with this slug already exists or conflicted.'),
    );
  }
  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to create model profile (HTTP ${response.status}).`),
    );
  }
  return data;
}

export async function updateModelProfileRequest(
  client: ApiClient,
  profileId: string,
  body: UpdateModelProfileRequest,
): Promise<ModelProfile> {
  const { data, error, response } = await client.PATCH('/api/v1/model-profiles/{profileId}', {
    params: {
      path: { profileId },
      header: {
        'Idempotency-Key': createIdempotencyKey('mdl-profile-update'),
      },
    },
    body,
  });

  if (response.status === 409) {
    throw new VersionConflictError(
      readProblemMessage(
        error,
        'Profile version conflict (409). Reload the latest version before saving.',
      ),
    );
  }
  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to update model profile (HTTP ${response.status}).`),
    );
  }
  return data;
}

export async function deleteModelProfileRequest(
  client: ApiClient,
  profileId: string,
): Promise<void> {
  const { error, response } = await client.DELETE('/api/v1/model-profiles/{profileId}', {
    params: {
      path: { profileId },
    },
  });

  if (!response.ok) {
    throw new Error(
      readProblemMessage(error, `Failed to delete model profile (HTTP ${response.status}).`),
    );
  }
}

export async function testModelProfileRequest(
  client: ApiClient,
  body: TestModelProfileRequest,
): Promise<SelectDecision> {
  const { data, error, response } = await client.POST('/api/v1/model-profiles:test', {
    body,
  });

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to test model profile (HTTP ${response.status}).`),
    );
  }
  return data;
}

export async function putAccountModelPolicyRequest(
  client: ApiClient,
  body: PutAccountModelPolicyRequest,
): Promise<AccountModelPolicy> {
  const { data, error, response } = await client.PUT('/api/v1/model-policy', {
    params: {
      header: {
        'Idempotency-Key': createIdempotencyKey('mdl-policy-put'),
      },
    },
    body,
  });

  if (response.status === 409) {
    throw new VersionConflictError(
      readProblemMessage(
        error,
        'Policy version conflict (409). Reload the latest governance policy before saving.',
      ),
    );
  }
  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to save model governance policy (HTTP ${response.status}).`),
    );
  }
  return data;
}

export async function deleteAccountModelPolicyOverrideRequest(
  client: ApiClient,
  overrideId: string,
): Promise<void> {
  const { error, response } = await client.DELETE('/api/v1/model-policy/overrides/{overrideId}', {
    params: {
      path: { overrideId },
    },
  });

  if (!response.ok) {
    throw new Error(
      readProblemMessage(error, `Failed to delete policy override (HTTP ${response.status}).`),
    );
  }
}

export function useModelProfilesQuery(scope?: ModelProfileScope, enabled = true) {
  const client = useApiClient();
  return useQuery({
    queryKey: modelProfilesKeys.list(scope),
    queryFn: ({ signal }) => fetchModelProfiles(client, scope, signal),
    enabled,
  });
}

export function useSelectableModelCatalogQuery(enabled = true) {
  const client = useApiClient();
  return useQuery({
    queryKey: modelProfilesKeys.catalog(),
    queryFn: ({ signal }) => fetchSelectableModelCatalog(client, signal),
    enabled,
  });
}

export function useAccountModelPolicyQuery(enabled = true) {
  const client = useApiClient();
  return useQuery({
    queryKey: modelProfilesKeys.policyBundle(),
    queryFn: ({ signal }) => fetchAccountModelPolicy(client, signal),
    enabled,
  });
}

export function useEffectiveModelPolicyQuery(enabled = true) {
  const client = useApiClient();
  return useQuery({
    queryKey: modelProfilesKeys.effectivePolicy(),
    queryFn: ({ signal }) => fetchEffectiveModelPolicy(client, signal),
    enabled,
  });
}

export function useCreateModelProfileMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: CreateModelProfileRequest) => createModelProfileRequest(client, body),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: modelProfilesKeys.all });
    },
  });
}

export function useUpdateModelProfileMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({
      profileId,
      body,
    }: {
      profileId: string;
      body: UpdateModelProfileRequest;
    }) => updateModelProfileRequest(client, profileId, body),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: modelProfilesKeys.all });
    },
  });
}

export function useDeleteModelProfileMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (profileId: string) => deleteModelProfileRequest(client, profileId),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: modelProfilesKeys.all });
    },
  });
}

export function useTestModelProfileMutation() {
  const client = useApiClient();
  return useMutation({
    mutationFn: (body: TestModelProfileRequest) => testModelProfileRequest(client, body),
  });
}

export function usePutAccountModelPolicyMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: PutAccountModelPolicyRequest) => putAccountModelPolicyRequest(client, body),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: modelProfilesKeys.all });
    },
  });
}

export function useDeletePolicyOverrideMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (overrideId: string) => deleteAccountModelPolicyOverrideRequest(client, overrideId),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: modelProfilesKeys.all });
    },
  });
}
