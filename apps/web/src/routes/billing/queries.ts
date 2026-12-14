import type { ApiClient, components } from '@hugo/api-client-ts';
import { createIdempotencyKey } from '../../app/api';

// Types already present in origin/main OpenAPI schema.gen.ts
export type RunUsageItem = components['schemas']['RunUsageItem'];
export type UsageTokenCounts = components['schemas']['UsageTokenCounts'];
export type PriceListEntry = components['schemas']['PriceListEntry'];
export type PerUserBudgetConfig = components['schemas']['PerUserBudgetConfig'];
export type PerUserBudgetMemberStatus = components['schemas']['PerUserBudgetMemberStatus'];
export type PerUserBudgetResponse = components['schemas']['PerUserBudgetResponse'];
export type PutPerUserBudgetRequest = components['schemas']['PutPerUserBudgetRequest'];

// Local TypeScript interfaces mirroring the INFER-CREDITS OpenAPI contract so
// packages/api-client-ts/src/schema.gen.ts stays 100% in sync with origin/main
// until INFER-CREDITS merges.
export interface Balance {
  balance_micros: number;
  reserved_micros: number;
  available_micros: number;
  currency: string;
  updated_at?: string;
  monthly_cloud_spend_micros?: number;
  monthly_limit_micros?: number;
  alert_threshold_pct?: number;
  hard_stop_enabled?: boolean;
}

export interface CheckoutRequest {
  amount_micros: number;
  currency?: string;
  success_url?: string;
  cancel_url?: string;
  metadata?: Record<string, string>;
}

export interface CheckoutSession {
  id: string;
  url: string;
  amount_micros: number;
  currency: string;
  status: string;
  expires_at?: string;
}

export interface Invoice {
  id: string;
  period_start: string;
  period_end: string;
  total_micros: number;
  provider_ref?: string;
  status: string;
}

export type BillingGroupBy =
  | 'model'
  | 'sku'
  | 'call_kind'
  | 'kind'
  | 'provider'
  | 'hosted_by'
  | 'bot'
  | 'run'
  | 'day';

export type BillingExportFormat = 'csv' | 'json';

export interface UsageSummaryGroup {
  key: string;
  hosted_by?: string;
  billing_mode?: string;
  event_count: number;
  tokens: UsageTokenCounts;
  seconds?: number;
  bytes?: number;
  provider_cost_micros: number;
  markup_micros: number;
  billed_cost_micros: number;
  estimated_provider_cost_micros: number;
}

export interface UsageSummary {
  group_by: BillingGroupBy;
  from?: string;
  to?: string;
  total_events: number;
  total_tokens: UsageTokenCounts;
  total_seconds?: number;
  total_bytes?: number;
  total_provider_cost_micros: number;
  total_markup_micros: number;
  total_billed_micros: number;
  total_estimated_provider_micros: number;
  cloud_billed_micros: number;
  byok_estimated_micros: number;
  local_events: number;
  groups: UsageSummaryGroup[];
}

export interface UsageExport {
  exported_at: string;
  format: BillingExportFormat;
  count: number;
  items: RunUsageItem[];
  next_cursor?: string;
}

export interface UsageBudget {
  id: string;
  bot_id?: string;
  monthly_limit_micros: number;
  alert_threshold_pct: number;
  hard_stop_enabled: boolean;
  last_alert_period?: string;
  version: number;
  updated_at: string;
  created_at: string;
}

export interface BillingBudgetResponse {
  period: string;
  monthly_cloud_spend_micros: number;
  budget?: UsageBudget | null;
  items: UsageBudget[];
}

export interface PutBillingBudgetRequest {
  bot_id?: string;
  monthly_limit_micros: number;
  alert_threshold_pct?: number;
  hard_stop_enabled?: boolean;
  base_version?: number;
  version?: number;
}

export type BillingScopeFilter = 'all' | 'hugo_cloud' | 'byok_local';
export type UsageRangePreset = '7d' | '30d' | '90d' | 'mtd';

export interface BillingExportResult {
  format: BillingExportFormat;
  filename: string;
  contentType: string;
  body: string;
  rowCount: number;
}

const EXPORT_PAGE_LIMIT = 200;
const MAX_EXPORT_PAGES = 50;

interface BillingClientCallResult<T> {
  data?: T;
  error?: unknown;
  response: Response;
}

interface RawBillingClient {
  GET: <T = unknown>(
    path: string,
    init?: Record<string, unknown>,
  ) => Promise<BillingClientCallResult<T>>;
  PUT: <T = unknown>(
    path: string,
    init?: Record<string, unknown>,
  ) => Promise<BillingClientCallResult<T>>;
  POST: <T = unknown>(
    path: string,
    init?: Record<string, unknown>,
  ) => Promise<BillingClientCallResult<T>>;
}

function rawBillingClient(api: ApiClient): RawBillingClient {
  return api as unknown as RawBillingClient;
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
  const value = (micros ?? 0) / 1_000_000;
  return new Intl.NumberFormat('en-US', {
    style: 'currency',
    currency: 'USD',
    minimumFractionDigits: 2,
    maximumFractionDigits: value > 0 && value < 0.01 ? 4 : 2,
  }).format(value);
}

export function formatTokenCount(count: number | undefined): string {
  return new Intl.NumberFormat('en-US').format(count ?? 0);
}

type BackendHostedBy = 'hugo_cloud' | 'byok' | 'local';

/**
 * Maps UI scope filter to the individual `hosted_by` query values accepted by
 * the billing backend (`normalizeHostedBy` only accepts a single enum value per request).
 * `byok_local` issues parallel `byok` + `local` requests and merges results client-side.
 */
export function scopeHostedByParams(
  scope: BillingScopeFilter,
): readonly (BackendHostedBy | undefined)[] {
  switch (scope) {
    case 'all':
      return [undefined];
    case 'hugo_cloud':
      return ['hugo_cloud'];
    case 'byok_local':
      return ['byok', 'local'];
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
      return items.filter((item) => item.hosted_by === 'hugo_cloud');
    case 'byok_local':
      return items.filter((item) => item.hosted_by === 'byok' || item.hosted_by === 'local');
    default: {
      const _exhaustive: never = scope;
      return _exhaustive;
    }
  }
}

function sumTokenCounts(...entries: readonly (UsageTokenCounts | undefined)[]): UsageTokenCounts {
  let inputTokens = 0;
  let uncachedInputTokens = 0;
  let cacheReadTokens = 0;
  let cacheWriteTokens = 0;
  let outputTokens = 0;
  let reasoningTokens = 0;
  let totalTokens = 0;
  let embeddingTokens = 0;
  let hasEmbedding = false;

  for (const t of entries) {
    if (!t) continue;
    inputTokens += t.input_tokens ?? 0;
    uncachedInputTokens += t.uncached_input_tokens ?? 0;
    cacheReadTokens += t.cache_read_tokens ?? 0;
    cacheWriteTokens += t.cache_write_tokens ?? 0;
    outputTokens += t.output_tokens ?? 0;
    reasoningTokens += t.reasoning_tokens ?? 0;
    totalTokens += t.total_tokens ?? 0;
    if (typeof t.embedding_tokens === 'number') {
      hasEmbedding = true;
      embeddingTokens += t.embedding_tokens;
    }
  }

  return {
    input_tokens: inputTokens,
    uncached_input_tokens: uncachedInputTokens,
    cache_read_tokens: cacheReadTokens,
    cache_write_tokens: cacheWriteTokens,
    output_tokens: outputTokens,
    reasoning_tokens: reasoningTokens,
    total_tokens: totalTokens,
    ...(hasEmbedding ? { embedding_tokens: embeddingTokens } : {}),
  };
}

function mergeUsageSummaries(
  summaries: readonly UsageSummary[],
  fallbackGroupBy: BillingGroupBy,
  window: { from: string; to: string },
): UsageSummary {
  if (summaries.length === 1 && summaries[0]) {
    return summaries[0];
  }
  const first = summaries[0];
  const groupMap = new Map<string, UsageSummaryGroup>();

  let totalEvents = 0;
  let totalTokens = sumTokenCounts();
  let totalSeconds = 0;
  let totalBytes = 0;
  let totalProviderCostMicros = 0;
  let totalMarkupMicros = 0;
  let totalBilledMicros = 0;
  let totalEstimatedProviderMicros = 0;
  let cloudBilledMicros = 0;
  let byokEstimatedMicros = 0;
  let localEvents = 0;

  for (const s of summaries) {
    totalEvents += s.total_events;
    totalTokens = sumTokenCounts(totalTokens, s.total_tokens);
    totalSeconds += s.total_seconds ?? 0;
    totalBytes += s.total_bytes ?? 0;
    totalProviderCostMicros += s.total_provider_cost_micros;
    totalMarkupMicros += s.total_markup_micros;
    totalBilledMicros += s.total_billed_micros;
    totalEstimatedProviderMicros += s.total_estimated_provider_micros;
    cloudBilledMicros += s.cloud_billed_micros;
    byokEstimatedMicros += s.byok_estimated_micros;
    localEvents += s.local_events;

    for (const g of s.groups) {
      const existing = groupMap.get(g.key);
      if (!existing) {
        groupMap.set(g.key, {
          ...g,
          tokens: sumTokenCounts(g.tokens),
        });
      } else {
        const sameHostedBy = existing.hosted_by && existing.hosted_by === g.hosted_by;
        const secondsSum = (existing.seconds ?? 0) + (g.seconds ?? 0);
        const bytesSum = (existing.bytes ?? 0) + (g.bytes ?? 0);
        groupMap.set(g.key, {
          key: existing.key,
          ...(sameHostedBy ? { hosted_by: existing.hosted_by } : {}),
          ...(sameHostedBy && existing.billing_mode === g.billing_mode
            ? { billing_mode: existing.billing_mode }
            : {}),
          event_count: existing.event_count + g.event_count,
          tokens: sumTokenCounts(existing.tokens, g.tokens),
          ...(secondsSum > 0 ? { seconds: secondsSum } : {}),
          ...(bytesSum > 0 ? { bytes: bytesSum } : {}),
          provider_cost_micros: existing.provider_cost_micros + g.provider_cost_micros,
          markup_micros: existing.markup_micros + g.markup_micros,
          billed_cost_micros: existing.billed_cost_micros + g.billed_cost_micros,
          estimated_provider_cost_micros:
            existing.estimated_provider_cost_micros + g.estimated_provider_cost_micros,
        });
      }
    }
  }

  const mergedGroups = [...groupMap.values()].sort(
    (a, b) =>
      b.billed_cost_micros +
      b.estimated_provider_cost_micros -
      (a.billed_cost_micros + a.estimated_provider_cost_micros) ||
      b.event_count - a.event_count ||
      a.key.localeCompare(b.key),
  );

  return {
    group_by: first?.group_by ?? fallbackGroupBy,
    from: first?.from ?? window.from,
    to: first?.to ?? window.to,
    total_events: totalEvents,
    total_tokens: totalTokens,
    ...(totalSeconds > 0 ? { total_seconds: totalSeconds } : {}),
    ...(totalBytes > 0 ? { total_bytes: totalBytes } : {}),
    total_provider_cost_micros: totalProviderCostMicros,
    total_markup_micros: totalMarkupMicros,
    total_billed_micros: totalBilledMicros,
    total_estimated_provider_micros: totalEstimatedProviderMicros,
    cloud_billed_micros: cloudBilledMicros,
    byok_estimated_micros: byokEstimatedMicros,
    local_events: localEvents,
    groups: mergedGroups,
  };
}

/**
 * Parses an RFC 5988 `Link` header and extracts the `cursor` query parameter
 * from the `rel="next"` link, if present.
 */
export function parseNextCursorFromLinkHeader(linkHeader: string | null): string | null {
  if (!linkHeader) return null;
  const parts = linkHeader.split(',');
  for (const part of parts) {
    const match = /<([^>]+)>/.exec(part);
    if (!match?.[1]) continue;
    if (!/;\s*rel="?next"?(?:\s|;|$)/i.test(part)) continue;
    try {
      const parsed = new URL(match[1], 'http://localhost');
      const cursor = parsed.searchParams.get('cursor');
      if (cursor && cursor.trim() !== '') {
        return cursor;
      }
    } catch {
      continue;
    }
  }
  return null;
}

/**
 * Merges raw server CSV bodies from multiple paginated / multi-scope export
 * responses while preserving every server `csvSafe`-escaped cell byte-for-byte
 * and keeping only the first header line.
 */
export function mergeRawCsvChunks(chunks: readonly string[]): { body: string; rowCount: number } {
  let headerLine = '';
  const bodySegments: string[] = [];
  let rowCount = 0;

  for (const raw of chunks) {
    if (!raw || raw.trim().length === 0) continue;
    const firstNewline = raw.indexOf('\n');
    if (firstNewline === -1) {
      if (!headerLine) {
        headerLine = raw.replace(/\r$/, '');
      }
      continue;
    }
    const thisHeader = raw.slice(0, firstNewline).replace(/\r$/, '');
    if (!headerLine && thisHeader.length > 0) {
      headerLine = thisHeader;
    }
    const remainder = raw.slice(firstNewline + 1);
    const trimmedTrailing = remainder.replace(/(?:\r?\n)+$/, '');
    if (trimmedTrailing.length > 0) {
      bodySegments.push(trimmedTrailing);
      // Count non-empty data rows without mutating or re-encoding cells.
      const lines = trimmedTrailing.split(/\r?\n/).filter((l) => l.length > 0);
      rowCount += lines.length;
    }
  }

  if (!headerLine) {
    return { body: '', rowCount: 0 };
  }
  const merged =
    bodySegments.length > 0 ? `${headerLine}\n${bodySegments.join('\n')}\n` : `${headerLine}\n`;
  return { body: merged, rowCount };
}

export const BILLING_BALANCE_KEY = ['billing', 'balance'] as const;
export const BILLING_BUDGET_KEY = ['billing', 'budget'] as const;
export const BILLING_PER_USER_BUDGET_KEY = ['billing', 'per-user-budget'] as const;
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

export async function fetchBalance(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<Balance> {
  const { data, error, response } = await rawBillingClient(api).GET<Balance>(
    '/api/v1/billing/balance',
    { signal },
  );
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
  const hostedByList = scopeHostedByParams(opts.scope);

  const pages = await Promise.all(
    hostedByList.map(async (hostedBy) => {
      const { data, error, response } = await rawBillingClient(api).GET<{
        items?: RunUsageItem[];
        next_cursor?: string;
      }>('/api/v1/billing/usage', {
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
        items: data?.items ?? [],
        nextCursor: data?.next_cursor,
      };
    }),
  );

  const seen = new Set<string>();
  const combined: RunUsageItem[] = [];
  for (const page of pages) {
    for (const item of page.items) {
      if (!seen.has(item.id)) {
        seen.add(item.id);
        combined.push(item);
      }
    }
  }
  combined.sort((a, b) => b.at.localeCompare(a.at));

  return {
    items: filterUsageItemsByScope(combined, opts.scope),
    nextCursor: pages.length === 1 ? pages[0]?.nextCursor : undefined,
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
  const window = computeUsageDateWindow(opts.range);
  const hostedByList = scopeHostedByParams(opts.scope);

  const summaries = await Promise.all(
    hostedByList.map(async (hostedBy) => {
      const { data, error, response } = await rawBillingClient(api).GET<UsageSummary>(
        '/api/v1/billing/usage/summary',
        {
          params: {
            query: {
              group_by: opts.groupBy,
              from: window.from,
              to: window.to,
              ...(hostedBy ? { hosted_by: hostedBy } : {}),
            },
          },
          signal: opts.signal,
        },
      );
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
    }),
  );

  return mergeUsageSummaries(summaries, opts.groupBy, window);
}

export async function fetchBillingBudget(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<BillingBudgetResponse | null> {
  const { data, error, response } = await rawBillingClient(api).GET<BillingBudgetResponse>(
    '/api/v1/billing/budget',
    { signal },
  );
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
  const { data, error, response } = await rawBillingClient(api).PUT<UsageBudget>(
    '/api/v1/billing/budget',
    {
      params: {
        header: { 'Idempotency-Key': createIdempotencyKey('budget') },
      },
      body: payload,
    },
  );
  if (error || !response.ok || !data) {
    throw new BillingApiError(
      extractBillingError(
        error,
        response.status === 403
          ? 'Permission denied updating monthly spend budget (HTTP 403).'
          : response.status === 409
            ? 'Budget was updated concurrently; refreshed latest version (HTTP 409).'
            : `Failed to save monthly spend budget (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }
  return data;
}

export async function fetchPerUserBudget(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<PerUserBudgetResponse | null> {
  const { data, error, response } = await api.GET('/api/v1/billing/per-user-budget', { signal });
  if (response.status === 404) return null;
  if (error || !response.ok) {
    throw new BillingApiError(
      extractBillingError(
        error,
        response.status === 403
          ? 'You do not have permission to view per-user budgets (HTTP 403).'
          : `Failed to load per-user budget (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }
  return data ?? null;
}

export async function savePerUserBudget(
  api: ApiClient,
  payload: PutPerUserBudgetRequest,
): Promise<PerUserBudgetResponse> {
  const { data, error, response } = await api.PUT('/api/v1/billing/per-user-budget', {
    params: {
      header: { 'Idempotency-Key': createIdempotencyKey('per-user-budget') },
    },
    body: payload,
  });
  if (error || !response.ok || !data) {
    throw new BillingApiError(
      extractBillingError(
        error,
        response.status === 403
          ? 'Permission denied updating per-user budget (HTTP 403).'
          : response.status === 409
            ? 'Per-user budget was updated concurrently; refresh and retry (HTTP 409).'
            : `Failed to save per-user budget (HTTP ${response.status}).`,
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
  const { data, error, response } = await rawBillingClient(api).GET<{ items?: Invoice[] }>(
    '/api/v1/billing/invoices',
    {
      params: { query: { limit: 50 } },
      signal,
    },
  );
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
  const { data, error, response } = await rawBillingClient(api).GET<{ items?: PriceListEntry[] }>(
    '/api/v1/billing/price-list',
    { signal },
  );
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
  idempotencyPrefix = 'checkout',
): Promise<CheckoutSession> {
  const { data, error, response } = await rawBillingClient(api).POST<CheckoutSession>(
    '/api/v1/billing/checkout',
    {
      params: {
        header: { 'Idempotency-Key': createIdempotencyKey(idempotencyPrefix) },
      },
      body: input,
    },
  );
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
  const hostedByList = scopeHostedByParams(opts.scope);
  const filename = `hugo-billing-usage-${opts.range}.${opts.format}`;
  const client = rawBillingClient(api);

  if (opts.format === 'json') {
    const scopeResults = await Promise.all(
      hostedByList.map(async (hostedBy) => {
        const items: RunUsageItem[] = [];
        let exportedAt: string | undefined;
        let cursor: string | undefined;
        const seenCursors = new Set<string>();

        for (let pageIndex = 0; pageIndex < MAX_EXPORT_PAGES; pageIndex += 1) {
          if (opts.signal?.aborted) break;
          const { data, error, response } = await client.GET<UsageExport>(
            '/api/v1/billing/usage/export',
            {
              params: {
                query: {
                  format: 'json',
                  from,
                  to,
                  limit: EXPORT_PAGE_LIMIT,
                  ...(hostedBy ? { hosted_by: hostedBy } : {}),
                  ...(cursor ? { cursor } : {}),
                },
              },
              headers: { Accept: 'application/json' },
              parseAs: 'json',
              signal: opts.signal,
            },
          );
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
          if (!exportedAt && data?.exported_at) {
            exportedAt = data.exported_at;
          }
          for (const item of data?.items ?? []) {
            items.push(item);
          }
          const next =
            data?.next_cursor ??
            parseNextCursorFromLinkHeader(response.headers.get('Link')) ??
            undefined;
          if (!next || seenCursors.has(next)) {
            break;
          }
          seenCursors.add(next);
          cursor = next;
        }
        return { exportedAt, items };
      }),
    );

    const seenIds = new Set<string>();
    const mergedItems: RunUsageItem[] = [];
    let firstExportedAt: string | undefined;
    for (const part of scopeResults) {
      if (!firstExportedAt && part.exportedAt) firstExportedAt = part.exportedAt;
      for (const item of part.items) {
        if (!seenIds.has(item.id)) {
          seenIds.add(item.id);
          mergedItems.push(item);
        }
      }
    }
    mergedItems.sort((a, b) => b.at.localeCompare(a.at));
    const mergedPayload: UsageExport = {
      exported_at: firstExportedAt ?? new Date().toISOString(),
      format: 'json',
      count: mergedItems.length,
      items: mergedItems,
    };
    return {
      format: 'json',
      filename,
      contentType: 'application/json',
      body: JSON.stringify(mergedPayload, null, 2),
      rowCount: mergedItems.length,
    };
  }

  // CSV export: page at limit <= 200 following Link rel="next", concatenating
  // raw server CSV bodies with a single header so csvSafe escaping stays intact.
  const csvChunksPerScope = await Promise.all(
    hostedByList.map(async (hostedBy) => {
      const chunks: string[] = [];
      let cursor: string | undefined;
      const seenCursors = new Set<string>();

      for (let pageIndex = 0; pageIndex < MAX_EXPORT_PAGES; pageIndex += 1) {
        if (opts.signal?.aborted) break;
        const { data, error, response } = await client.GET<string>(
          '/api/v1/billing/usage/export',
          {
            params: {
              query: {
                format: 'csv',
                from,
                to,
                limit: EXPORT_PAGE_LIMIT,
                ...(hostedBy ? { hosted_by: hostedBy } : {}),
                ...(cursor ? { cursor } : {}),
              },
            },
            headers: { Accept: 'text/csv' },
            parseAs: 'text',
            signal: opts.signal,
          },
        );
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
        if (typeof data === 'string' && data.length > 0) {
          chunks.push(data);
        }
        const next = parseNextCursorFromLinkHeader(response.headers.get('Link')) ?? undefined;
        if (!next || seenCursors.has(next)) {
          break;
        }
        seenCursors.add(next);
        cursor = next;
      }
      return chunks;
    }),
  );

  const flatChunks = csvChunksPerScope.flat();
  const { body, rowCount } = mergeRawCsvChunks(flatChunks);
  return {
    format: 'csv',
    filename,
    contentType: 'text/csv',
    body,
    rowCount,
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
