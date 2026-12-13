import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  createIdempotencyKey,
  useApiClient,
  type ApiClient,
  type components,
  type operations,
} from '../../app/api';

export type PolicyRule = components['schemas']['PolicyRule'];
export type PolicyRuleInput = components['schemas']['PolicyRuleInput'];
export type PolicyRulesPutInput = components['schemas']['PolicyRulesPutInput'];
export type PolicyRulesPutResult = components['schemas']['PolicyRulesPutResult'];
export type PolicyTestAction = components['schemas']['PolicyTestAction'];
export type PolicyTestInput = components['schemas']['PolicyTestInput'];
export type PolicyTestResult = components['schemas']['PolicyTestResult'];
export type Problem = components['schemas']['Problem'];

export type ListPolicyRulesResponse =
  operations['listPolicyRules']['responses'][200]['content']['application/json'];

export const POLICY_SCOPES = ['org', 'user', 'conversation', 'plugin', 'default'] as const;
export type PolicyScope = (typeof POLICY_SCOPES)[number];

export const POLICY_OUTCOMES = ['allow', 'ask', 'block', 'deny'] as const;
export type PolicyOutcome = (typeof POLICY_OUTCOMES)[number];

export const POLICY_ACTION_KINDS = [
  'read',
  'change',
  'exec',
  'pay',
  'send',
  'publish',
  'delete',
  'share',
  'credential_change',
  'account_setting',
] as const;

export const POLICY_TEST_MODES = ['ask', 'auto', 'full'] as const;
export type PolicyTestMode = (typeof POLICY_TEST_MODES)[number];

export const POLICIES_QUERY_KEY = ['hugo', 'policy-rules'] as const;

export class PoliciesApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly pointer?: string;

  constructor(message: string, status: number, problem?: Partial<Problem>) {
    super(message);
    this.name = 'PoliciesApiError';
    this.status = status;
    this.code = problem?.code;
    this.pointer = problem?.pointer;
  }
}

function toApiError(error: unknown, status: number, fallback: string): PoliciesApiError {
  if (error && typeof error === 'object') {
    const p = error as Partial<Problem>;
    const detail = typeof p.detail === 'string' && p.detail.trim() ? p.detail.trim() : '';
    const title = typeof p.title === 'string' && p.title.trim() ? p.title.trim() : '';
    const pointerSuffix = p.pointer ? ` (${p.pointer})` : '';
    return new PoliciesApiError(`${detail || title || fallback}${pointerSuffix}`, status, p);
  }
  return new PoliciesApiError(fallback, status);
}

export async function fetchPolicyRules(
  api: ApiClient,
  scope?: string,
  signal?: AbortSignal,
): Promise<ListPolicyRulesResponse> {
  const res = await api.GET('/api/v1/policies', {
    params: scope ? { query: { scope } } : undefined,
    signal,
  });
  if (res.error || !res.data) {
    throw toApiError(res.error, res.response.status, 'Could not load approval policy rules.');
  }
  return res.data;
}

export function usePolicyRulesQuery(enabled: boolean, scope?: string) {
  const api = useApiClient();
  return useQuery<ListPolicyRulesResponse>({
    queryKey: [...POLICIES_QUERY_KEY, scope ?? 'all'] as const,
    enabled,
    queryFn: ({ signal }) => fetchPolicyRules(api, scope, signal),
  });
}

export function usePutPolicyRulesMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<PolicyRulesPutResult, PoliciesApiError, PolicyRulesPutInput>({
    mutationFn: async (body) => {
      const res = await api.PUT('/api/v1/policies', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('policy-put') },
        },
        body,
      });
      if (res.error || !res.data) {
        throw toApiError(res.error, res.response.status, 'Could not save policy rules.');
      }
      return res.data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: POLICIES_QUERY_KEY });
    },
  });
}

export function useTestPolicyRulesMutation() {
  const api = useApiClient();

  return useMutation<PolicyTestResult, PoliciesApiError, PolicyTestInput>({
    mutationFn: async (body) => {
      const res = await api.POST('/api/v1/policies/test', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('policy-test') },
        },
        body,
      });
      if (res.error || !res.data) {
        throw toApiError(res.error, res.response.status, 'Could not evaluate policy test.');
      }
      return res.data;
    },
  });
}
