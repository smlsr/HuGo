import { QueryClient, QueryClientProvider, onlineManager } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  ApiClientProvider,
  AuthProvider,
  createAuthController,
  createHugoApiClient,
  createMemoryTokenStore,
  toPermissionSet,
  type PermissionCheck,
} from '../../app';
import {
  BillingRoute,
  type Balance,
  type BillingBudgetResponse,
  type BillingExportResult,
  type CheckoutSession,
  type Invoice,
  type RunUsageItem,
  type UsageSummary,
} from './index';

const OWNER_PERMS: readonly PermissionCheck[] = [
  { obj: 'billing', act: 'read' },
  { obj: 'billing', act: 'admin' },
  { obj: 'self', act: 'read' },
];

const READONLY_BILLING_PERMS: readonly PermissionCheck[] = [
  { obj: 'billing', act: 'read' },
  { obj: 'self', act: 'read' },
];

const VIEWER_PERMS: readonly PermissionCheck[] = [
  { obj: 'bot', act: 'read' },
  { obj: 'self', act: 'read' },
];

const SAMPLE_BALANCE: Balance = {
  balance_micros: 45_000_000,
  reserved_micros: 2_000_000,
  available_micros: 43_000_000,
  currency: 'usd',
  monthly_cloud_spend_micros: 12_500_000,
  monthly_limit_micros: 500_000_000,
  alert_threshold_pct: 80,
  hard_stop_enabled: false,
};

const SAMPLE_USAGE_ITEMS: RunUsageItem[] = [
  {
    id: '01J00000000000000000000U01',
    at: '2026-12-12T17:00:00Z',
    kind: 'llm',
    call_kind: 'turn',
    hosted_by: 'hugo_cloud',
    billing_mode: 'hugo_cloud',
    provider: 'anthropic',
    model: 'claude-sonnet-4-5',
    sku: 'llm:anthropic:claude-sonnet-4-5',
    tokens: {
      input_tokens: 15_000,
      uncached_input_tokens: 5_000,
      cache_read_tokens: 8_000,
      cache_write_tokens: 2_000,
      output_tokens: 3_000,
      reasoning_tokens: 1_200,
      total_tokens: 19_200,
    },
    latency_ms: 820,
    outcome: 'ok',
    provider_cost_micros: 100_000,
    markup_micros: 15_000,
    billed_cost_micros: 115_000,
    estimated_provider_cost_micros: 100_000,
  },
  {
    id: '01J00000000000000000000U02',
    at: '2026-12-12T17:15:00Z',
    kind: 'llm',
    call_kind: 'autoreview',
    hosted_by: 'byok',
    billing_mode: 'byok',
    provider: 'openai',
    model: 'gpt-5',
    sku: 'llm:openai:gpt-5',
    tokens: {
      input_tokens: 9_000,
      uncached_input_tokens: 4_000,
      cache_read_tokens: 5_000,
      cache_write_tokens: 0,
      output_tokens: 1_500,
      reasoning_tokens: 600,
      total_tokens: 11_100,
    },
    latency_ms: 540,
    outcome: 'ok',
    provider_cost_micros: 0,
    markup_micros: 0,
    billed_cost_micros: 0,
    estimated_provider_cost_micros: 75_000,
  },
];

function buildSummary(groupBy: UsageSummary['group_by'], hostedBy?: string | null): UsageSummary {
  const groups =
    hostedBy === 'byok'
      ? [
          {
            key: groupBy === 'call_kind' ? 'autoreview' : 'gpt-5',
            hosted_by: 'byok',
            billing_mode: 'byok',
            event_count: 1,
            tokens: SAMPLE_USAGE_ITEMS[1]!.tokens,
            provider_cost_micros: 0,
            markup_micros: 0,
            billed_cost_micros: 0,
            estimated_provider_cost_micros: 75_000,
          },
        ]
      : [
          {
            key: groupBy === 'call_kind' ? 'turn' : 'claude-sonnet-4-5',
            hosted_by: 'hugo_cloud',
            billing_mode: 'hugo_cloud',
            event_count: 1,
            tokens: SAMPLE_USAGE_ITEMS[0]!.tokens,
            provider_cost_micros: 100_000,
            markup_micros: 15_000,
            billed_cost_micros: 115_000,
            estimated_provider_cost_micros: 100_000,
          },
        ];

  return {
    group_by: groupBy,
    total_events: hostedBy ? 1 : 2,
    total_tokens: {
      input_tokens: 24_000,
      uncached_input_tokens: 9_000,
      cache_read_tokens: 13_000,
      cache_write_tokens: 2_000,
      output_tokens: 4_500,
      reasoning_tokens: 1_800,
      total_tokens: 30_300,
    },
    total_provider_cost_micros: 100_000,
    total_markup_micros: 15_000,
    total_billed_micros: hostedBy === 'byok' ? 0 : 115_000,
    total_estimated_provider_micros: 175_000,
    cloud_billed_micros: 12_500_000,
    byok_estimated_micros: 75_000,
    local_events: 4,
    groups,
  };
}

const SAMPLE_BUDGET: BillingBudgetResponse = {
  period: '2026-12',
  monthly_cloud_spend_micros: 12_500_000,
  budget: {
    id: '01J00000000000000000000BG1',
    monthly_limit_micros: 500_000_000,
    alert_threshold_pct: 80,
    hard_stop_enabled: false,
    version: 3,
    updated_at: '2026-12-10T00:00:00Z',
    created_at: '2026-12-01T00:00:00Z',
  },
  items: [],
};

const SAMPLE_INVOICES: Invoice[] = [
  {
    id: '01J000000000000000000INV01',
    period_start: '2026-11-01T00:00:00Z',
    period_end: '2026-12-01T00:00:00Z',
    total_micros: 25_000_000,
    provider_ref: 'in_stripe_001',
    status: 'paid',
  },
];

function renderBilling(opts: {
  permissions?: readonly PermissionCheck[];
  fetchImpl: typeof fetch;
  onCheckoutOpen?: (session: CheckoutSession) => void;
  onExportDownload?: (result: BillingExportResult) => void;
  forcedState?: 'loading' | 'empty' | 'error' | 'ready' | 'offline';
}) {
  const tokenStore = createMemoryTokenStore({ accessToken: 'test-token' });
  const { client } = createHugoApiClient({
    baseUrl: 'http://localhost',
    tokenStore,
    fetch: opts.fetchImpl,
  });
  const auth = createAuthController({
    apiClient: client,
    tokenStore,
    initialState: {
      status: 'authenticated',
      user: {
        id: 'usr_owner',
        email: 'owner@acme.test',
        name: 'Acme Owner',
        accountId: 'acct_acme',
      },
      permissions: toPermissionSet(opts.permissions ?? OWNER_PERMS),
      permissionsLoaded: true,
    },
  });
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider client={client}>
        <AuthProvider controller={auth}>
          <BillingRoute
            forcedState={opts.forcedState}
            onCheckoutOpen={opts.onCheckoutOpen}
            onExportDownload={opts.onExportDownload}
          />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

function createHappyBillingFetch(hooks?: {
  onCheckout?: (body: Record<string, unknown>, req: Request) => void;
  onBudgetPut?: (body: Record<string, unknown>, req: Request) => void;
  onUsageUrl?: (url: URL) => void;
  onSummaryUrl?: (url: URL) => void;
}) {
  return vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
    const req = input instanceof Request ? input : new Request(String(input));
    const url = new URL(req.url, 'http://localhost');

    if (url.pathname === '/api/v1/billing/balance') {
      return new Response(JSON.stringify(SAMPLE_BALANCE), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (url.pathname === '/api/v1/billing/usage') {
      hooks?.onUsageUrl?.(url);
      return new Response(JSON.stringify({ items: SAMPLE_USAGE_ITEMS }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (url.pathname === '/api/v1/billing/usage/summary') {
      hooks?.onSummaryUrl?.(url);
      const groupBy = (url.searchParams.get('group_by') ?? 'model') as UsageSummary['group_by'];
      const hostedBy = url.searchParams.get('hosted_by');
      return new Response(JSON.stringify(buildSummary(groupBy, hostedBy)), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (url.pathname === '/api/v1/billing/usage/export') {
      const format = url.searchParams.get('format') ?? 'csv';
      if (format === 'json') {
        return new Response(
          JSON.stringify({
            exported_at: '2026-12-12T18:00:00Z',
            format: 'json',
            count: SAMPLE_USAGE_ITEMS.length,
            items: SAMPLE_USAGE_ITEMS,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(
        'id,at,hosted_by,model,total_tokens,billed_cost_micros\n01J00000000000000000000U01,2026-12-12T17:00:00Z,hugo_cloud,claude-sonnet-4-5,19200,115000\n',
        { status: 200, headers: { 'Content-Type': 'text/csv' } },
      );
    }
    if (url.pathname === '/api/v1/billing/budget' && req.method === 'GET') {
      return new Response(JSON.stringify(SAMPLE_BUDGET), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (url.pathname === '/api/v1/billing/budget' && req.method === 'PUT') {
      const body = (await req.json()) as Record<string, unknown>;
      hooks?.onBudgetPut?.(body, req);
      return new Response(
        JSON.stringify({
          id: '01J00000000000000000000BG1',
          monthly_limit_micros: Number(body.monthly_limit_micros),
          alert_threshold_pct: Number(body.alert_threshold_pct),
          hard_stop_enabled: Boolean(body.hard_stop_enabled),
          version: Number(body.base_version ?? 0) + 1,
          updated_at: '2026-12-12T18:00:00Z',
          created_at: '2026-12-01T00:00:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/billing/checkout' && req.method === 'POST') {
      const body = (await req.json()) as Record<string, unknown>;
      hooks?.onCheckout?.(body, req);
      return new Response(
        JSON.stringify({
          id: 'cs_test_01',
          url: 'https://billing.fake.local/checkout/cs_test_01',
          amount_micros: Number(body.amount_micros ?? 25_000_000),
          currency: 'usd',
          status: 'open',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/billing/invoices') {
      return new Response(JSON.stringify({ items: SAMPLE_INVOICES }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (url.pathname === '/api/v1/billing/price-list') {
      return new Response(JSON.stringify({ items: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    return new Response('{}', { status: 404 });
  });
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
  onlineManager.setOnline(true);
  window.dispatchEvent(new Event('online'));
});

describe('WEB-BILLING (S23: Billing and usage + CR-012)', () => {
  it('AC1: Given seeded owner@acme.test on /portal/billing, when billing-buy is activated, then checkout opens', async () => {
    const user = userEvent.setup();
    const checkouts: CheckoutSession[] = [];
    const requests: Array<{ body: Record<string, unknown>; key: string | null }> = [];

    renderBilling({
      fetchImpl: createHappyBillingFetch({
        onCheckout: (body, req) => requests.push({ body, key: req.headers.get('Idempotency-Key') }),
      }),
      onCheckoutOpen: (s) => checkouts.push(s),
    });

    const buyBtn = await screen.findByTestId('billing-buy');
    await user.click(buyBtn);

    expect(await screen.findByTestId('billing-checkout-banner')).toHaveTextContent('cs_test_01');
    expect(checkouts).toHaveLength(1);
    expect(checkouts[0]?.url).toContain('cs_test_01');
    expect(requests[0]?.key).toMatch(/^checkout-/);
    expect(requests[0]?.body.amount_micros).toBe(25_000_000);
  });

  it('AC2: When usage-range changes usage table updates, and invoice-open opens the invoice dialog', async () => {
    const user = userEvent.setup();
    const seenUsageUrls: string[] = [];

    renderBilling({
      fetchImpl: createHappyBillingFetch({
        onUsageUrl: (url) => seenUsageUrls.push(url.toString()),
      }),
    });

    expect(await screen.findByTestId('billing-usage-table')).toBeInTheDocument();
    const beforeCount = seenUsageUrls.length;

    await user.selectOptions(screen.getByTestId('usage-range'), '7d');
    await waitFor(() => {
      expect(seenUsageUrls.length).toBeGreaterThan(beforeCount);
    });

    await user.click(screen.getByTestId('invoice-open'));
    expect(await screen.findByTestId('billing-invoice-dialog')).toHaveTextContent(
      '01J000000000000000000INV01',
    );
    expect(screen.getByTestId('billing-invoice-dialog')).toHaveTextContent('in_stripe_001');
  });

  it('AC-CR012-1: Exercises billing-scope-filter, usage-group-by, usage-export, budget-save, $0 Cloud BYOK separation, and 6-bucket token breakdown', async () => {
    const user = userEvent.setup();
    const summaryUrls: string[] = [];
    const budgetPuts: Record<string, unknown>[] = [];
    const downloads: BillingExportResult[] = [];

    renderBilling({
      fetchImpl: createHappyBillingFetch({
        onSummaryUrl: (url) => summaryUrls.push(url.toString()),
        onBudgetPut: (body) => budgetPuts.push(body),
      }),
      onExportDownload: (res) => downloads.push(res),
    });

    expect(await screen.findByTestId('billing-card-byok-local')).toHaveTextContent('$0.00');
    expect(screen.getByTestId('billing-card-cloud-billed')).toHaveTextContent('$12.50');
    // Verify 6 token buckets displayed in summary row (5,000 uncached, 8,000 cache read, 2,000 cache write, 3,000 out, 1,200 reasoning, 19,200 total).
    const firstSummaryRow = await screen.findByTestId('summary-row-claude-sonnet-4-5');
    expect(firstSummaryRow).toHaveTextContent('5,000');
    expect(firstSummaryRow).toHaveTextContent('8,000');
    expect(firstSummaryRow).toHaveTextContent('2,000');
    expect(firstSummaryRow).toHaveTextContent('3,000');
    expect(firstSummaryRow).toHaveTextContent('1,200');
    expect(firstSummaryRow).toHaveTextContent('19,200');

    // Switch scope filter to BYOK / Local ($0 Cloud).
    await user.selectOptions(screen.getByTestId('billing-scope-filter'), 'byok_local');
    await waitFor(() => {
      expect(screen.getByTestId('summary-row-gpt-5')).toBeInTheDocument();
      expect(screen.queryByTestId('usage-row-01J00000000000000000000U01')).not.toBeInTheDocument();
      expect(screen.getByTestId('usage-row-01J00000000000000000000U02')).toBeInTheDocument();
    });

    // Switch group_by to call_kind.
    await user.selectOptions(screen.getByTestId('usage-group-by'), 'call_kind');
    await waitFor(() => {
      expect(summaryUrls.some((u) => u.includes('group_by=call_kind'))).toBe(true);
      expect(screen.getByTestId('summary-row-autoreview')).toBeInTheDocument();
    });

    // Export usage ledger (CSV).
    await user.click(screen.getByTestId('usage-export'));
    expect(await screen.findByTestId('billing-notice')).toHaveTextContent('CSV');
    expect(downloads).toHaveLength(1);
    expect(downloads[0]?.format).toBe('csv');

    // Save monthly budget with optimistic base_version.
    const limitInput = screen.getByTestId('budget-limit-input');
    await user.clear(limitInput);
    await user.type(limitInput, '750');
    await user.click(screen.getByTestId('budget-hard-stop-toggle'));
    await user.click(screen.getByTestId('budget-save'));

    await waitFor(() => {
      expect(budgetPuts).toHaveLength(1);
    });
    expect(budgetPuts[0]?.monthly_limit_micros).toBe(750_000_000);
    expect(budgetPuts[0]?.hard_stop_enabled).toBe(true);
    expect(budgetPuts[0]?.base_version).toBe(3);
  });

  it('AC3: Given API answers 403 or client is offline, renders error/offline state with retry and no unhandled exception', async () => {
    const user = userEvent.setup();
    let balanceCalls = 0;

    const happy = createHappyBillingFetch();
    const fetchImpl = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const req = input instanceof Request ? input : new Request(String(input));
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/billing/balance') {
        balanceCalls += 1;
        if (balanceCalls === 1) {
          return new Response(
            JSON.stringify({ title: 'Forbidden', detail: 'Billing denied', status: 403 }),
            { status: 403, headers: { 'Content-Type': 'application/problem+json' } },
          );
        }
      }
      return happy(input);
    });

    renderBilling({ fetchImpl });

    const retryBtn = await screen.findByTestId('billing-retry');
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    expect(screen.getByText(/Billing denied/)).toBeInTheDocument();

    await user.click(retryBtn);
    expect(await screen.findByTestId('billing-card-balance')).toBeInTheDocument();

    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });

    expect(await screen.findByTestId('billing-status-pill')).toHaveTextContent('Offline');
    expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    expect(screen.getByTestId('billing-retry')).toBeInTheDocument();
  });

  it('AC4: Given viewer@acme.test or billing:read-only user, disallowed actions are hidden strictly from getMyPermissions', async () => {
    // 1. Read-only billing user can view usage, but billing-buy and budget-save are hidden.
    const { unmount } = renderBilling({
      permissions: READONLY_BILLING_PERMS,
      fetchImpl: createHappyBillingFetch(),
    });

    expect(await screen.findByTestId('billing-card-balance')).toBeInTheDocument();
    expect(screen.queryByTestId('billing-buy')).not.toBeInTheDocument();
    expect(screen.queryByTestId('budget-save')).not.toBeInTheDocument();
    unmount();

    // 2. Viewer without billing:read sees shell-forbidden and zero billing controls.
    renderBilling({
      permissions: VIEWER_PERMS,
      fetchImpl: createHappyBillingFetch(),
    });
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
    expect(screen.queryByTestId('billing-buy')).not.toBeInTheDocument();
    expect(screen.queryByTestId('budget-save')).not.toBeInTheDocument();
  });

  it('AC5 & AC6: Renders loading and empty states cleanly with text status pills', async () => {
    const fetchImpl = createHappyBillingFetch();
    const { unmount } = renderBilling({ fetchImpl, forcedState: 'loading' });
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    expect(screen.getByTestId('billing-status-pill')).toHaveTextContent('Loading');
    unmount();

    renderBilling({ fetchImpl, forcedState: 'empty' });
    expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    expect(screen.getByTestId('billing-status-pill')).toHaveTextContent('No usage yet');
  });
});
