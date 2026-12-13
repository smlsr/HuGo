import type { ApiClient, components, operations } from '@hugo/api-client-ts';
import { createIdempotencyKey } from '../../app/api';

export type Balance = components['schemas']['Balance'];
export type RunUsageItem = components['schemas']['RunUsageItem'];
export type UsageTokenCounts = components['schemas']['UsageTokenCounts'];
export type UsageSummary = components['schemas']['UsageSummary'];
export type UsageSummaryGroup = components['schemas']['UsageSummaryGroup'];
export type UsageExport = components['schemas']['UsageExport'];
export type UsageBudget = components['schemas']['UsageBudget'];
export type BillingBudgetResponse = components['schemas']['BillingBudgetResponse'];
export type PutBillingBudgetRequest = components['schemas']['PutBillingBudgetRequest'];
export type CheckoutRequest = components['schemas']['CheckoutRequest'];
export type CheckoutSession = components['schemas']['CheckoutSession'];
export type Invoice = components['schemas']['Invoice'];
export type PriceListEntry = components['schemas']['PriceListEntry'];

export type BillingGroupBy = NonNullable<
  NonNullable<operations['getUsageSummary']['parameters']['query']>['group_by']
>;
export type BillingExportFormat = NonNullable<
  NonNullable<operations['exportUsage']['parameters']['query']>['format']
>;

export type BillingScopeFilter = 'all' | 'hugo_cloud' | 'byok_local';
export type UsageRangePreset = '7d' | '30d' | '90d' | 'mtd';

export interface BillingExportResult {
  format: BillingExportFormat;
  filename: string;
  contentType: string;
  body: string;
  rowCount: number;
}

export class BillingApiError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.name = 'BillingApiError';
    this.status = status;
  }
}

export function extractBillingError(error: unknown, fallback: string): string {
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

export function computeUsageDateWindow(
  preset: UsageRangePreset,
  now: Date = new Date(),
): { from: string; to: string } {
  const to = now.toISOString();
  const start = new Date(now.getTime());
  switch (preset) {
    case '7d':
      start.setUTCDate(start.getUTCDate() - 7);
      break;
    case '30d':
      start.setUTCDate(start.getUTCDate() - 30);
      break;
    case '90d':
      start.setUTCDate(start.getUTCDate() - 90);
      break;
    case 'mtd':
      start.setUTCDate(1);
      start.setUTCHours(0, 0, 0, 0);
      break;
    default: {
      const _exhaustive: never = preset;
      return _exhaustive;
    }
  }
  return { from: start.toISOString(), to };
}

export function formatMicrosUsd(micros: number | undefined): string {
  const dollars = (micros ?? 0) / 1_000_000;
  return new Intl.NumberFormat('en-US', {
    style: 'currency',
    currency: 'USD',
    minimumFractionDigits: 2,
    maximumFractionDigits: dollars > 0 && dollars < 0.01 ? 4 : 2,
  }).format(dollars);
}

export function formatTokenCount(count: number | undefined): string {
  return new Intl.NumberFormat('en-US').format(count ?? 0);
}

export function scopeQueryHostedBy(
  scope: BillingScopeFilter,
): 'hugo_cloud' | 'byok' | 'local' | undefined {
  switch (scope) {
    case 'hugo_cloud':
      return 'hugo_cloud';
    case 'byok_local':
      return 'byok';
    case 'all':
      return undefined;
    default: {
      const _exhaustive: never = scope;
      return _exhaustive;
    }
  }
}

export function filterUsageItemsByScope(
  items: readonly RunUsageItem[],
  scope: BillingScopeFilter,
): RunUsageItem[] {
  switch (scope) {
    case 'all':
      return [...items];
    case 'hugo_cloud':
      return items.filter(
        (item) => item.hosted_by === 'hugo_cloud' || item.billing_mode === 'hugo_cloud',
      );
    case 'byok_local':
      return items.filter(
        (item) =>
          item.hosted_by === 'byok' ||
          item.hosted_by === 'local' ||
          item.billing_mode === 'byok' ||
          item.billing_mode === 'local',
      );
    default: {
      const _exhaustive: never = scope;
      return _exhaustive;
    }
  }
}

export const BILLING_BALANCE_KEY = ['billing', 'balance'] as const;
export const BILLING_BUDGET_KEY = ['billing', 'budget'] as const;
export const BILLING_INVOICES_KEY = ['billing', 'invoices'] as const;
export const BILLING_PRICELIST_KEY = ['billing', 'price-list'] as const;

export function billingUsageKey(range: UsageRangePreset, scope: BillingScopeFilter) {
  return ['billing', 'usage', range, scope] as const;
}

export function billingSummaryKey(
  range: UsageRangePreset,
  scope: BillingScopeFilter,
  groupBy: BillingGroupBy,
) {
  return ['billing', 'usage-summary', range, scope, groupBy] as const;
}

export async function fetchBalance(api: ApiClient, signal?: AbortSignal): Promise<Balance> {
  const { data, error, response } = await api.GET('/api/v1/billing/balance', { signal });
  if (error || !response.ok || !data) {
    throw new BillingApiError(
      extractBillingError(
        error,
        response.status === 403
          ? 'You do not have permission to view billing balance (HTTP 403).'
          : `Failed to load billing balance (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }
  return data;
}

export async function fetchUsageLedger(
  api: ApiClient,
  opts: { range: UsageRangePreset; scope: BillingScopeFilter; signal?: AbortSignal },
): Promise<{ items: RunUsageItem[]; nextCursor?: string }> {
  const { from, to } = computeUsageDateWindow(opts.range);
  const hostedBy = opts.scope === 'hugo_cloud' ? 'hugo_cloud' : undefined;
  const { data, error, response } = await api.GET('/api/v1/billing/usage', {
    params: {
      query: {
        from,
        to,
        limit: 100,
        ...(hostedBy ? { hosted_by: hostedBy } : {}),
      },
    },
    signal: opts.signal,
  });
  if (error || !response.ok) {
    throw new BillingApiError(
      extractBillingError(
        error,
        response.status === 403
          ? 'You do not have permission to view billing usage (HTTP 403).'
          : `Failed to load billing usage (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }
  return {
    items: filterUsageItemsByScope(data?.items ?? [], opts.scope),
    nextCursor: data?.next_cursor,
  };
}

export async function fetchUsageSummary(
  api: ApiClient,
  opts: {
    range: UsageRangePreset;
    scope: BillingScopeFilter;
    groupBy: BillingGroupBy;
    signal?: AbortSignal;
  },
): Promise<UsageSummary> {
  const { from, to } = computeUsageDateWindow(opts.range);
  const hostedBy = scopeQueryHostedBy(opts.scope);
  const { data, error, response } = await api.GET('/api/v1/billing/usage/summary', {
    params: {
      query: {
        group_by: opts.groupBy,
        from,
        to,
        ...(hostedBy ? { hosted_by: hostedBy } : {}),
      },
    },
    signal: opts.signal,
  });
  if (error || !response.ok || !data) {
    throw new BillingApiError(
      extractBillingError(
        error,
        response.status === 403
          ? 'You do not have permission to view usage summary (HTTP 403).'
          : `Failed to load usage summary (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }
  return data;
}

export async function fetchBillingBudget(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<BillingBudgetResponse | null> {
  const { data, error, response } = await api.GET('/api/v1/billing/budget', { signal });
  if (response.status === 404) return null;
  if (error || !response.ok) {
    throw new BillingApiError(
      extractBillingError(error, `Failed to load billing budget (HTTP ${response.status}).`),
      response.status,
    );
  }
  return data ?? null;
}

export async function saveBillingBudget(
  api: ApiClient,
  payload: PutBillingBudgetRequest,
): Promise<UsageBudget> {
  const { data, error, response } = await api.PUT('/api/v1/billing/budget', {
    params: {
      header: { 'Idempotency-Key': createIdempotencyKey('budget') },
    },
    body: payload,
  });
  if (error || !response.ok || !data) {
    throw new BillingApiError(
      extractBillingError(
        error,
        response.status === 403
          ? 'Permission denied updating monthly spend budget (HTTP 403).'
          : response.status === 409
            ? 'Budget was updated concurrently; refresh and try again (HTTP 409).'
            : `Failed to save monthly spend budget (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }
  return data;
}

export async function fetchInvoices(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<Invoice[]> {
  const { data, error, response } = await api.GET('/api/v1/billing/invoices', {
    params: { query: { limit: 50 } },
    signal,
  });
  if (error || !response.ok) {
    throw new BillingApiError(
      extractBillingError(error, `Failed to load invoices (HTTP ${response.status}).`),
      response.status,
    );
  }
  return data?.items ?? [];
}

export async function fetchPriceListOptional(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<PriceListEntry[]> {
  const { data, error, response } = await api.GET('/api/v1/billing/price-list', { signal });
  if (response.status === 404) return [];
  if (error || !response.ok) {
    throw new BillingApiError(
      extractBillingError(error, `Failed to load rate card (HTTP ${response.status}).`),
      response.status,
    );
  }
  return data?.items ?? [];
}

export async function createCreditCheckout(
  api: ApiClient,
  input: CheckoutRequest,
): Promise<CheckoutSession> {
  const { data, error, response } = await api.POST('/api/v1/billing/checkout', {
    params: {
      header: { 'Idempotency-Key': createIdempotencyKey('checkout') },
    },
    body: input,
  });
  if (error || !response.ok || !data) {
    throw new BillingApiError(
      extractBillingError(
        error,
        response.status === 403
          ? 'Permission denied starting credit checkout (HTTP 403).'
          : `Failed to create checkout session (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }
  return data;
}

export async function exportUsageLedger(
  api: ApiClient,
  opts: {
    format: BillingExportFormat;
    range: UsageRangePreset;
    scope: BillingScopeFilter;
    signal?: AbortSignal;
  },
): Promise<BillingExportResult> {
  const { from, to } = computeUsageDateWindow(opts.range);
  const hostedBy = scopeQueryHostedBy(opts.scope);
  const { data, error, response } = await api.GET('/api/v1/billing/usage/export', {
    params: {
      query: {
        format: opts.format,
        from,
        to,
        limit: 500,
        ...(hostedBy ? { hosted_by: hostedBy } : {}),
      },
    },
    headers: {
      Accept: opts.format === 'json' ? 'application/json' : 'text/csv',
    },
    parseAs: opts.format === 'json' ? 'json' : 'text',
    signal: opts.signal,
  });

  if (error || !response.ok) {
    throw new BillingApiError(
      extractBillingError(
        error,
        response.status === 403
          ? 'Permission denied exporting usage ledger (HTTP 403).'
          : `Failed to export usage ledger (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }

  const filename = `hugo-billing-usage-${opts.range}.${opts.format}`;
  if (opts.format === 'json') {
    const payload = data as UsageExport | undefined;
    return {
      format: 'json',
      filename,
      contentType: 'application/json',
      body: JSON.stringify(payload ?? { format: 'json', count: 0, items: [] }, null, 2),
      rowCount: payload?.count ?? payload?.items?.length ?? 0,
    };
  }

  const csvBody = typeof data === 'string' ? data : '';
  const nonEmpty = csvBody
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean);
  return {
    format: 'csv',
    filename,
    contentType: 'text/csv',
    body: csvBody,
    rowCount: Math.max(0, nonEmpty.length - 1),
  };
}

export function triggerBillingDownload(result: BillingExportResult): void {
  if (typeof document === 'undefined' || typeof URL === 'undefined' || !URL.createObjectURL) {
    return;
  }
  const blob = new Blob([result.body], { type: result.contentType });
  const objectUrl = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = objectUrl;
  link.download = result.filename;
  link.style.display = 'none';
  document.body.appendChild(link);
  link.click();
  document.body.removeChild(link);
  if (typeof URL.revokeObjectURL === 'function') {
    URL.revokeObjectURL(objectUrl);
  }
}
