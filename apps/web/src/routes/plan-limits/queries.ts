import type { ApiClient, components } from '@hugo/api-client-ts';
import { createIdempotencyKey } from '../../app/api';
import { createCreditCheckout, type CheckoutSession } from '../billing/queries';

export type Entitlements = components['schemas']['Entitlements'];
export type EntitlementLimits = components['schemas']['EntitlementLimits'];
export type EntitlementUsage = components['schemas']['EntitlementUsage'];
export type EntitlementOverrideEntry = components['schemas']['EntitlementOverrideEntry'];
export type MemberAllocation = components['schemas']['MemberAllocation'];
export type PerMemberLimits = components['schemas']['PerMemberLimits'];
export type AggregateTeamLimits = components['schemas']['AggregateTeamLimits'];
export type UpdateOrgLimitsRequest = components['schemas']['UpdateOrgLimitsRequest'];
export type EntitlementUsageTrendsResponse = components['schemas']['EntitlementUsageTrendsResponse'];
export type EntitlementUsageTrendPoint = components['schemas']['EntitlementUsageTrendPoint'];
export type EntitlementMemberUsageSummary = components['schemas']['EntitlementMemberUsageSummary'];
export type Account = components['schemas']['Account'];
export type { CheckoutSession };

export const PLAN_ENTITLEMENTS_KEY = ['plan', 'entitlements'] as const;

export function planUsageTrendsKey(days: number) {
  return ['plan', 'usage-trends', days] as const;
}

export function planAccountKey(accountId: string) {
  return ['plan', 'account', accountId] as const;
}

export class PlanLimitsApiError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.name = 'PlanLimitsApiError';
    this.status = status;
  }
}

export function extractPlanError(error: unknown, fallback: string): string {
  if (error && typeof error === 'object') {
    const rec = error as Record<string, unknown>;
    if (typeof rec.detail === 'string' && rec.detail.trim() !== '') {
      return rec.detail;
    }
    if (typeof rec.title === 'string' && rec.title.trim() !== '') {
      return rec.title;
    }
    if (typeof rec.message === 'string' && rec.message.trim() !== '') {
      return rec.message;
    }
  }
  return fallback;
}

export async function fetchEntitlements(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<Entitlements | null> {
  const { data, error, response } = await api.GET('/api/v1/entitlements', { signal });
  if (error || !response.ok) {
    throw new PlanLimitsApiError(
      extractPlanError(
        error,
        response.status === 403
          ? 'You do not have permission to view plan entitlements (HTTP 403).'
          : `Failed to load plan entitlements (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }
  return data ?? null;
}

export async function fetchEntitlementUsageTrends(
  api: ApiClient,
  days = 14,
  signal?: AbortSignal,
): Promise<EntitlementUsageTrendsResponse | null> {
  const { data, error, response } = await api.GET('/api/v1/entitlements/usage-trends', {
    params: { query: { days } },
    signal,
  });
  if (response.status === 404) {
    return null;
  }
  if (error || !response.ok) {
    throw new PlanLimitsApiError(
      extractPlanError(error, `Failed to load usage trends (HTTP ${response.status}).`),
      response.status,
    );
  }
  return data ?? null;
}

export async function updateOrgLimits(
  api: ApiClient,
  body: UpdateOrgLimitsRequest,
): Promise<Entitlements> {
  const { data, error, response } = await api.PUT('/api/v1/entitlements/limits', {
    params: {
      header: { 'Idempotency-Key': createIdempotencyKey('org-limits') },
    },
    body,
  });
  if (error || !response.ok || !data) {
    throw new PlanLimitsApiError(
      extractPlanError(
        error,
        response.status === 403
          ? 'Permission denied updating organization limits (HTTP 403).'
          : `Failed to update organization limits (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }
  return data;
}

export async function fetchPlanAccount(
  api: ApiClient,
  accountId: string,
  signal?: AbortSignal,
): Promise<Account | null> {
  const { data, error, response } = await api.GET('/api/v1/accounts/{accountId}', {
    params: { path: { accountId } },
    signal,
  });
  if (response.status === 404) {
    return null;
  }
  if (error || !response.ok) {
    throw new PlanLimitsApiError(
      extractPlanError(error, `Failed to load account metadata (HTTP ${response.status}).`),
      response.status,
    );
  }
  return data ?? null;
}

export async function startPlanUpgradeCheckout(
  api: ApiClient,
  opts: { currentPlanId: string; targetPlanId: string },
): Promise<CheckoutSession> {
  const origin =
    typeof window !== 'undefined' ? window.location.origin : 'https://hugo.localtest.me';
  try {
    return await createCreditCheckout(
      api,
      {
        amount_micros: 49_000_000,
        currency: 'usd',
        success_url: `${origin}/portal/plan?upgrade=success`,
        cancel_url: `${origin}/portal/plan?upgrade=cancel`,
        metadata: {
          action: 'plan_upgrade',
          from_plan: opts.currentPlanId,
          target_plan: opts.targetPlanId,
        },
      },
      'plan-upgrade',
    );
  } catch (err) {
    if (err instanceof Error && 'status' in err && typeof err.status === 'number') {
      throw new PlanLimitsApiError(err.message, err.status);
    }
    throw err;
  }
}

export function resolveNextUpgradePlan(currentPlanId: string): string | null {
  switch (currentPlanId.trim().toLowerCase()) {
    case 'free':
      return 'pro';
    case 'pro':
      return 'team';
    case 'team':
    default:
      return null;
  }
}

export function usagePercent(used: number, limit: number): number {
  if (limit <= 0) return 100;
  return Math.min(100, Math.round((used / limit) * 100));
}
