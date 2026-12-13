import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { ApiClient, EventEnvelopeBase } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';

// Local mirrors of CAP-MDL-API OpenAPI/AsyncAPI contracts until CAP-MDL-API
// merges to main and `make gen` regenerates `@hugo/api-client-ts`.
export type ModelProfileScope = 'user' | 'bot' | 'account';
export type ModelRoutingMode = 'cloud' | 'profile' | 'manual';
export type ModelReasoningEffort = 'auto' | 'none' | 'low' | 'medium' | 'high' | 'max';
export type ModelLockMode = 'unrestricted' | 'curated' | 'profile_locked' | 'cloud_auto_only';
export type ModelCostTier = 'economy' | 'standard' | 'flagship' | 'unlimited';
export type ModelComplexity = 'easy' | 'medium' | 'large' | 'expert';
export type ModelProviderScope = 'cloud' | 'local';
export type ModelDecisionSource = 'direct' | 'router_fast' | 'fallback_heuristic';

export interface ModelProfile {
  id: string;
  scope: ModelProfileScope;
  owner_user_id?: string;
  bot_id?: string;
  slug: string;
  name: string;
  description?: string;
  instructions: string;
  fallback_model_ref: string;
  default_reasoning_effort: ModelReasoningEffort;
  is_default: boolean;
  locked_by_org: boolean;
  version: number;
  created_at: string;
  updated_at: string;
}

export interface ModelProfileList {
  items: ModelProfile[];
  next_cursor?: string;
}

export interface CreateModelProfileRequest {
  scope: ModelProfileScope;
  bot_id?: string;
  slug: string;
  name: string;
  description?: string;
  instructions: string;
  fallback_model_ref: string;
  default_reasoning_effort?: ModelReasoningEffort;
  is_default?: boolean;
  locked_by_org?: boolean;
}

export interface UpdateModelProfileRequest {
  version: number;
  slug?: string;
  name?: string;
  description?: string;
  instructions?: string;
  fallback_model_ref?: string;
  default_reasoning_effort?: ModelReasoningEffort;
  is_default?: boolean;
  locked_by_org?: boolean;
}

export interface PromptHints {
  approx_tokens?: number;
  attachment_count?: number;
  has_images?: boolean;
  requires_tools?: boolean;
  requires_vision?: boolean;
  recent_turn_count?: number;
}

export interface SelectionCandidate {
  model_ref: string;
  provider_scope: ModelProviderScope;
  provider: string;
  model_id: string;
  display_name?: string;
  aliases?: string[];
  cost_tier: ModelCostTier;
  supports_reasoning_effort?: boolean;
  supports_tools?: boolean;
  supports_vision?: boolean;
  context_window?: number;
  router_eligible?: boolean;
}

export interface TestModelProfileRequest {
  profile_id?: string;
  profile_text?: string;
  fallback_model_ref?: string;
  bot_id?: string;
  sample_prompt: string;
  hints?: PromptHints;
  local_candidates?: SelectionCandidate[];
}

export interface SelectDecision {
  selection_id: string;
  conversation_id?: string;
  mode_requested: ModelRoutingMode;
  profile_id?: string;
  resolved_target: string;
  provider_scope: ModelProviderScope;
  provider?: string;
  model_id?: string;
  reasoning_effort: ModelReasoningEffort;
  complexity?: ModelComplexity;
  rationale_short?: string;
  decision_source: ModelDecisionSource;
  router_latency_ms?: number;
  staged: boolean;
  stage_expires_at?: string;
}

export interface AccountModelPolicy {
  id: string;
  bot_id?: string;
  role_name?: string;
  lock_mode: ModelLockMode;
  allowed_modes: ModelRoutingMode[];
  locked_profile_id?: string;
  default_cloud_model?: string;
  allowed_cloud_models?: string[];
  allowed_local_providers?: string[];
  allow_local_byok: boolean;
  allow_custom_profile_text: boolean;
  max_reasoning_effort: ModelReasoningEffort;
  max_cost_tier: ModelCostTier;
  updated_by?: string;
  version: number;
  updated_at: string;
}

export interface AccountModelPolicyBundle {
  default_policy?: AccountModelPolicy | null;
  items: AccountModelPolicy[];
}

export interface PutAccountModelPolicyRequest {
  bot_id?: string;
  role_name?: string;
  lock_mode: ModelLockMode;
  allowed_modes?: ModelRoutingMode[];
  locked_profile_id?: string;
  default_cloud_model?: string;
  allowed_cloud_models?: string[];
  allowed_local_providers?: string[];
  allow_local_byok?: boolean;
  allow_custom_profile_text?: boolean;
  max_reasoning_effort?: ModelReasoningEffort;
  max_cost_tier?: ModelCostTier;
  version?: number;
}

export interface EffectiveModelPolicy {
  bot_id?: string;
  role_name?: string;
  lock_mode: ModelLockMode;
  allowed_modes: ModelRoutingMode[];
  locked_profile_id?: string;
  default_cloud_model?: string;
  allowed_cloud_models?: string[];
  allowed_local_providers?: string[];
  allow_local_byok: boolean;
  allow_custom_profile_text: boolean;
  max_reasoning_effort: ModelReasoningEffort;
  max_cost_tier: ModelCostTier;
  applied_policy_ids: string[];
}

export interface SelectableModelCatalog {
  items: SelectionCandidate[];
  effective_policy: EffectiveModelPolicy;
}

export interface ModelPolicyChangedEvent extends EventEnvelopeBase {
  readonly type: 'model.policy.changed';
  data: {
    policy_id: string;
    lock_mode: ModelLockMode;
    version: number;
    allow_custom_profile_text?: boolean;
    allow_local_byok?: boolean;
    bot_id?: string | null;
    locked_profile_id?: string | null;
    max_cost_tier?: ModelCostTier;
    max_reasoning_effort?: ModelReasoningEffort;
    op?: 'upserted' | 'deleted';
    role_name?: string | null;
  };
}

export interface ModelProfileChangedEvent extends EventEnvelopeBase {
  readonly type: 'model.profile.changed';
  data: {
    profile_id: string;
    scope: ModelProfileScope;
    version: number;
    op: 'created' | 'updated' | 'deleted';
    bot_id?: string | null;
    locked_by_org?: boolean;
    owner_user_id?: string | null;
    slug?: string;
  };
}

export type ModelGovernanceLiveEvent = ModelProfileChangedEvent | ModelPolicyChangedEvent;

interface RawFetchResult<T> {
  data?: T;
  error?: unknown;
  response: Response;
}

interface ModelProfilesRawClient {
  GET<T>(
    path: string,
    init?: {
      params?: {
        path?: Record<string, string>;
        query?: Record<string, string | number | boolean | undefined>;
        header?: Record<string, string>;
      };
      signal?: AbortSignal;
    },
  ): Promise<RawFetchResult<T>>;
  POST<T>(
    path: string,
    init?: {
      params?: {
        path?: Record<string, string>;
        header?: Record<string, string>;
      };
      body?: unknown;
    },
  ): Promise<RawFetchResult<T>>;
  PATCH<T>(
    path: string,
    init?: {
      params?: {
        path?: Record<string, string>;
        header?: Record<string, string>;
      };
      body?: unknown;
    },
  ): Promise<RawFetchResult<T>>;
  PUT<T>(
    path: string,
    init?: {
      params?: {
        path?: Record<string, string>;
        header?: Record<string, string>;
      };
      body?: unknown;
    },
  ): Promise<RawFetchResult<T>>;
  DELETE<T>(
    path: string,
    init?: {
      params?: {
        path?: Record<string, string>;
        header?: Record<string, string>;
      };
    },
  ): Promise<RawFetchResult<T>>;
}

function asRawClient(client: ApiClient): ModelProfilesRawClient {
  return client as unknown as ModelProfilesRawClient;
}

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
  const { data, error, response } = await asRawClient(client).GET<ModelProfileList>(
    '/api/v1/model-profiles',
    {
      params: {
        query: scope ? { scope } : {},
      },
      signal,
    },
  );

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
  const { data, error, response } = await asRawClient(client).GET<SelectableModelCatalog>(
    '/api/v1/models/catalog',
    {
      params: { query: {} },
      signal,
    },
  );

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
  const { data, error, response } = await asRawClient(client).GET<AccountModelPolicyBundle>(
    '/api/v1/model-policy',
    {
      signal,
    },
  );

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
  const { data, error, response } = await asRawClient(client).GET<EffectiveModelPolicy>(
    '/api/v1/model-policy/effective',
    {
      params: { query: {} },
      signal,
    },
  );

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
  const { data, error, response } = await asRawClient(client).POST<ModelProfile>(
    '/api/v1/model-profiles',
    {
      params: {
        header: {
          'Idempotency-Key': createIdempotencyKey('mdl-profile-create'),
        },
      },
      body,
    },
  );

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
  const { data, error, response } = await asRawClient(client).PATCH<ModelProfile>(
    '/api/v1/model-profiles/{profileId}',
    {
      params: {
        path: { profileId },
        header: {
          'Idempotency-Key': createIdempotencyKey('mdl-profile-update'),
        },
      },
      body,
    },
  );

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
  const { error, response } = await asRawClient(client).DELETE<void>(
    '/api/v1/model-profiles/{profileId}',
    {
      params: {
        path: { profileId },
      },
    },
  );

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
  const { data, error, response } = await asRawClient(client).POST<SelectDecision>(
    '/api/v1/model-profiles:test',
    {
      body,
    },
  );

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
  const { data, error, response } = await asRawClient(client).PUT<AccountModelPolicy>(
    '/api/v1/model-policy',
    {
      params: {
        header: {
          'Idempotency-Key': createIdempotencyKey('mdl-policy-put'),
        },
      },
      body,
    },
  );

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
  const { error, response } = await asRawClient(client).DELETE<void>(
    '/api/v1/model-policy/overrides/{overrideId}',
    {
      params: {
        path: { overrideId },
      },
    },
  );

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
