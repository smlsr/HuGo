import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  createIdempotencyKey,
  useApiClient,
  type ApiClient,
  type components,
  type operations,
} from '../../app/api';

export type FleetReport = components['schemas']['FleetReport'];
export type FleetServiceRow = components['schemas']['FleetServiceRow'];
export type Plan = components['schemas']['Plan'];
export type PutPlanRequest = components['schemas']['PutPlanRequest'];
export type Entitlements = components['schemas']['Entitlements'];
export type EntitlementOverrideEntry = components['schemas']['EntitlementOverrideEntry'];
export type PutEntitlementOverridesRequest =
  components['schemas']['PutEntitlementOverridesRequest'];
export type InferenceModel = components['schemas']['InferenceModel'];
export type PriceListEntry = components['schemas']['PriceListEntry'];
export type PutPriceListEntryRequest = components['schemas']['PutPriceListEntryRequest'];
export type ClientPlatform = components['schemas']['ClientPlatform'];
export type ClientVersionPolicy = components['schemas']['ClientVersionPolicy'];
export type PutClientVersionPolicyRequest =
  components['schemas']['PutClientVersionPolicyRequest'];
export type KnownConnectorDirectoryEntry =
  components['schemas']['KnownConnectorDirectoryEntry'];
export type KnownDirectoryEntry = components['schemas']['KnownDirectoryEntry'];
export type PutKnownDirectoryEntryRequest =
  components['schemas']['PutKnownDirectoryEntryRequest'];
export type Problem = components['schemas']['Problem'];

export type ListPlansResponse =
  operations['listPlans']['responses'][200]['content']['application/json'];
export type ListInferenceModelsResponse =
  operations['listInferenceModels']['responses'][200]['content']['application/json'];
export type ListKnownDirectoryResponse =
  operations['listKnownDirectory']['responses'][200]['content']['application/json'];

export const CLIENT_PLATFORMS: readonly ClientPlatform[] = [
  'web',
  'macos',
  'windows',
  'linux',
  'ios',
  'android',
  'hugod',
] as const;

export const SKU_KINDS = [
  'llm',
  'router',
  'embedding',
  'multimodal',
  'computer',
  'browser',
  'mcp',
  'routine',
  'storage',
] as const;

export const UNIT_KINDS = [
  'token',
  'second',
  'minute',
  'execution',
  'gb_month',
  'gb_egress',
  'image',
] as const;

export const CONNECTOR_KINDS = ['mcp', 'openapi', 'a2a', 'top20'] as const;
export const CONNECTOR_TRANSPORTS = ['streamable_http', 'sse', 'stdio'] as const;
export const CONNECTOR_AUTH_METHODS = ['oauth21', 'api_key', 'oidc', 'none'] as const;
export const CONNECTOR_TRUST_TIERS = [
  'verified_first_party',
  'verified_vendor',
  'community',
] as const;

export const OPERATOR_FLEET_KEY = ['hugo', 'operator', 'fleet'] as const;
export const OPERATOR_PLANS_KEY = ['hugo', 'operator', 'plans'] as const;
export const OPERATOR_MODELS_KEY = ['hugo', 'operator', 'price-list'] as const;
export const OPERATOR_DIRECTORY_KEY = ['hugo', 'operator', 'directory'] as const;
export function operatorVersionPolicyKey(platform: ClientPlatform) {
  return ['hugo', 'operator', 'version-policy', platform] as const;
}

export class OperatorApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly pointer?: string;

  constructor(message: string, status: number, problem?: Partial<Problem>) {
    super(message);
    this.name = 'OperatorApiError';
    this.status = status;
    this.code = problem?.code;
    this.pointer = problem?.pointer;
  }
}

function toApiError(error: unknown, status: number, fallback: string): OperatorApiError {
  if (error && typeof error === 'object') {
    const p = error as Partial<Problem>;
    const detail = typeof p.detail === 'string' && p.detail.trim() ? p.detail.trim() : '';
    const title = typeof p.title === 'string' && p.title.trim() ? p.title.trim() : '';
    const pointerSuffix = p.pointer ? ` (${p.pointer})` : '';
    return new OperatorApiError(`${detail || title || fallback}${pointerSuffix}`, status, p);
  }
  return new OperatorApiError(fallback, status);
}

export async function fetchOperatorCore(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<{ fleet: FleetReport; plans: Plan[] }> {
  const [fleetRes, plansRes] = await Promise.all([
    api.GET('/api/v1/admin/fleet', { signal }),
    api.GET('/api/v1/admin/plans', { signal }),
  ]);
  if (fleetRes.error || !fleetRes.data) {
    throw toApiError(
      fleetRes.error,
      fleetRes.response.status,
      'Could not load fleet health detail.',
    );
  }
  if (plansRes.error || !plansRes.data) {
    throw toApiError(
      plansRes.error,
      plansRes.response.status,
      'Could not load subscription plans.',
    );
  }
  return {
    fleet: fleetRes.data,
    plans: plansRes.data.items ?? [],
  };
}

export function useOperatorCoreQuery(enabled: boolean) {
  const api = useApiClient();
  return useQuery<{ fleet: FleetReport; plans: Plan[] }>({
    queryKey: [...OPERATOR_FLEET_KEY, ...OPERATOR_PLANS_KEY],
    enabled,
    queryFn: ({ signal }) => fetchOperatorCore(api, signal),
  });
}

export function useOperatorPriceListQuery(enabled: boolean) {
  const api = useApiClient();
  return useQuery<ListInferenceModelsResponse>({
    queryKey: OPERATOR_MODELS_KEY,
    enabled,
    queryFn: async ({ signal }) => {
      const res = await api.GET('/api/v1/inference/models', { signal });
      if (res.error || !res.data) {
        throw toApiError(
          res.error,
          res.response.status,
          'Could not load SKU price list.',
        );
      }
      return res.data;
    },
  });
}

export function useClientVersionPolicyQuery(platform: ClientPlatform, enabled: boolean) {
  const api = useApiClient();
  return useQuery<ClientVersionPolicy>({
    queryKey: operatorVersionPolicyKey(platform),
    enabled,
    queryFn: async ({ signal }) => {
      const res = await api.GET('/api/v1/client/version-policy', {
        params: { query: { platform } },
        signal,
      });
      if (res.error || !res.data) {
        throw toApiError(
          res.error,
          res.response.status,
          `Could not load client version policy for ${platform}.`,
        );
      }
      return res.data;
    },
  });
}

export function useKnownDirectoryQuery(enabled: boolean) {
  const api = useApiClient();
  return useQuery<ListKnownDirectoryResponse>({
    queryKey: OPERATOR_DIRECTORY_KEY,
    enabled,
    queryFn: async ({ signal }) => {
      const res = await api.GET('/api/v1/integrations/directory', { signal });
      if (res.error || !res.data) {
        throw toApiError(
          res.error,
          res.response.status,
          'Could not load known connector directory.',
        );
      }
      return res.data;
    },
  });
}

export function usePutPlanMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<Plan, OperatorApiError, { planId: string; body: PutPlanRequest }>({
    mutationFn: async ({ planId, body }) => {
      const res = await api.PUT('/api/v1/admin/plans/{planId}', {
        params: {
          path: { planId },
          header: { 'Idempotency-Key': createIdempotencyKey('plan-put') },
        },
        body,
      });
      if (res.error || !res.data) {
        throw toApiError(res.error, res.response.status, 'Could not save subscription plan.');
      }
      return res.data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({
        queryKey: [...OPERATOR_FLEET_KEY, ...OPERATOR_PLANS_KEY],
      });
    },
  });
}

export function usePutEntitlementOverridesMutation() {
  const api = useApiClient();

  return useMutation<
    Entitlements,
    OperatorApiError,
    { accountId: string; body: PutEntitlementOverridesRequest }
  >({
    mutationFn: async ({ accountId, body }) => {
      const res = await api.PUT('/api/v1/admin/accounts/{accountId}/entitlement-overrides', {
        params: {
          path: { accountId },
          header: { 'Idempotency-Key': createIdempotencyKey('entitlement-override') },
        },
        body,
      });
      if (res.error || !res.data) {
        throw toApiError(
          res.error,
          res.response.status,
          'Could not save account entitlement overrides.',
        );
      }
      return res.data;
    },
  });
}

export function usePutPriceListEntryMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<PriceListEntry, OperatorApiError, PutPriceListEntryRequest>({
    mutationFn: async (body) => {
      const res = await api.PUT('/api/v1/operator/price-list', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('sku-price-put') },
        },
        body,
      });
      if (res.error || !res.data) {
        throw toApiError(
          res.error,
          res.response.status,
          'Could not publish versioned SKU price list window.',
        );
      }
      return res.data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: OPERATOR_MODELS_KEY });
    },
  });
}

export function usePutClientVersionPolicyMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<
    ClientVersionPolicy,
    OperatorApiError,
    { platform: ClientPlatform; body: PutClientVersionPolicyRequest }
  >({
    mutationFn: async ({ platform, body }) => {
      const res = await api.PUT('/api/v1/admin/client-version-policies/{platform}', {
        params: {
          path: { platform },
          header: { 'Idempotency-Key': createIdempotencyKey('version-policy-put') },
        },
        body,
      });
      if (res.error || !res.data) {
        throw toApiError(
          res.error,
          res.response.status,
          'Could not update client version policy.',
        );
      }
      return res.data;
    },
    onSuccess: async (saved, variables) => {
      queryClient.setQueryData(operatorVersionPolicyKey(variables.platform), saved);
      await queryClient.invalidateQueries({
        queryKey: operatorVersionPolicyKey(variables.platform),
      });
    },
  });
}

export function usePutKnownDirectoryEntryMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<
    KnownDirectoryEntry,
    OperatorApiError,
    { entryId: string; body: PutKnownDirectoryEntryRequest }
  >({
    mutationFn: async ({ entryId, body }) => {
      const res = await api.PUT('/api/v1/admin/integrations/directory/{entryId}', {
        params: {
          path: { entryId },
          header: { 'Idempotency-Key': createIdempotencyKey('directory-entry-put') },
        },
        body,
      });
      if (res.error || !res.data) {
        throw toApiError(
          res.error,
          res.response.status,
          'Could not save known connector directory entry.',
        );
      }
      return res.data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: OPERATOR_DIRECTORY_KEY });
    },
  });
}
