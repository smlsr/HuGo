import { useEffect, useRef, useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useApiClient } from '../../app/api';
import { PermissionGate, useAuth, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  CollapsiblePanel,
  CollapsibleRoot,
  CollapsibleTrigger,
  DialogClose,
  DialogContent,
  DialogRoot,
  EntityLabel,
  Input,
  ScreenState,
  StatusPill,
  Switch,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import {
  BILLING_BALANCE_KEY,
  BILLING_BUDGET_KEY,
  BILLING_INVOICES_KEY,
  BILLING_PRICELIST_KEY,
  BillingApiError,
  billingSummaryKey,
  billingUsageKey,
  createCreditCheckout,
  exportUsageLedger,
  fetchBalance,
  fetchBillingBudget,
  fetchInvoices,
  fetchPriceListOptional,
  fetchUsageLedger,
  fetchUsageSummary,
  formatMicrosUsd,
  formatTokenCount,
  saveBillingBudget,
  triggerBillingDownload,
  type BillingBudgetResponse,
  type BillingExportFormat,
  type BillingExportResult,
  type BillingGroupBy,
  type BillingScopeFilter,
  type CheckoutSession,
  type Invoice,
  type UsageRangePreset,
} from './queries';
import { PerUserBudgetSection } from './PerUserBudgetSection';

export interface BillingRouteProps {
  /** Optional lifecycle override for deterministic state rendering tests. */
  forcedState?: ScreenLifecycleState;
  /** Optional checkout callback override (avoids window.open side effects in tests). */
  onCheckoutOpen?: (session: CheckoutSession) => void;
  /** Optional download callback override for deterministic unit testing. */
  onExportDownload?: (result: BillingExportResult) => void;
}

function hostedByBadge(hostedBy: string): { tone: StatusTone; label: string } {
  switch (hostedBy) {
    case 'hugo_cloud':
    case 'platform_managed':
      return { tone: 'info', label: 'HuGo Cloud (Billed)' };
    case 'byok':
    case 'tenant_byok':
      return { tone: 'ok', label: 'BYOK ($0 Cloud)' };
    case 'local':
      return { tone: 'idle', label: 'Local ($0 Cloud)' };
    case 'platform_included':
      return { tone: 'ok', label: 'Included ($0 Cloud)' };
    default:
      return { tone: 'idle', label: hostedBy || 'Unknown' };
  }
}

function formatMicrosForInput(micros: number): string {
  const dollars = micros / 1_000_000;
  return Number(dollars.toFixed(6)).toString();
}

function invoiceStatusBadge(status: string): { tone: StatusTone; label: string } {
  switch (status.toLowerCase()) {
    case 'paid':
      return { tone: 'ok', label: 'Paid' };
    case 'open':
      return { tone: 'warn', label: 'Open' };
    case 'void':
      return { tone: 'idle', label: 'Void' };
    case 'uncollectible':
      return { tone: 'error', label: 'Uncollectible' };
    default:
      return { tone: 'info', label: status || 'Pending' };
  }
}

/**
 * S23 — Billing and usage (`/portal/billing`, `WEB-BILLING` + `CR-012`).
 *
 * Binds to `getBalance`, `listUsage`, `getUsageSummary`, `exportUsage`,
 * `getBillingBudget`, `putBillingBudget`, `listPriceList`, `createCheckout`,
 * and `listInvoices` via `@hugo/api-client-ts`.
 *
 * Strictly separates HuGo Cloud billed spend from BYOK / Local `$0 Cloud` usage,
 * exposes all six CR-012 token breakdown buckets, gates mutations via Casbin
 * `billing:admin`, and renders all five lifecycle states with text status pills.
 */
function budgetConfigKey(
  accountId: string,
  budget: BillingBudgetResponse['budget'],
): string {
  if (!budget) return `${accountId}:none`;
  return `${accountId}:${budget.id}:${budget.version}:${budget.monthly_limit_micros}:${budget.alert_threshold_pct}:${String(budget.hard_stop_enabled)}`;
}

export function BillingRoute({
  forcedState,
  onCheckoutOpen,
  onExportDownload,
}: BillingRouteProps = {}) {
  const api = useApiClient();
  const auth = useAuth();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const accountId = auth.user?.accountId ?? '';
  const canReadBilling = hasPermission('billing', 'read');
  const canAdminBilling = hasPermission('billing', 'admin');

  const [usageRange, setUsageRange] = useState<UsageRangePreset>('30d');
  const [scopeFilter, setScopeFilter] = useState<BillingScopeFilter>('all');
  const [groupBy, setGroupBy] = useState<BillingGroupBy>('model');
  const [exportFormat, setExportFormat] = useState<BillingExportFormat>('csv');
  const [topUpUsd, setTopUpUsd] = useState<number>(25);

  const [budgetLimitUsd, setBudgetLimitUsd] = useState<string>('');
  const [budgetAlertPct, setBudgetAlertPct] = useState<string>('80');
  const [budgetHardStop, setBudgetHardStop] = useState<boolean>(false);
  const [isBudgetDirty, setIsBudgetDirty] = useState<boolean>(false);
  const [hydratedBudgetKey, setHydratedBudgetKey] = useState<string | null>(null);
  const [hydratedBudgetVersion, setHydratedBudgetVersion] = useState<number>(0);
  const [recoveringBudgetConflict, setRecoveringBudgetConflict] = useState<boolean>(false);
  const accountIdRef = useRef<string>(accountId);
  accountIdRef.current = accountId;
  const conflictRecoverySeqRef = useRef<number>(0);
  const isMountedRef = useRef<boolean>(true);
  useEffect(() => {
    isMountedRef.current = true;
    return () => {
      isMountedRef.current = false;
    };
  }, []);

  const [checkoutSession, setCheckoutSession] = useState<CheckoutSession | null>(null);
  const [selectedInvoice, setSelectedInvoice] = useState<Invoice | null>(null);
  const [notice, setNotice] = useState<{
    tone: StatusTone;
    label: string;
    message: string;
  } | null>(null);

  const queriesEnabled = forcedState === undefined && permissionsLoaded && canReadBilling && online;

  const balanceQuery = useQuery({
    queryKey: BILLING_BALANCE_KEY,
    enabled: queriesEnabled,
    queryFn: ({ signal }) => fetchBalance(api, signal),
  });

  const summaryQuery = useQuery({
    queryKey: billingSummaryKey(usageRange, scopeFilter, groupBy),
    enabled: queriesEnabled,
    queryFn: ({ signal }) =>
      fetchUsageSummary(api, { range: usageRange, scope: scopeFilter, groupBy, signal }),
  });

  const usageQuery = useQuery({
    queryKey: billingUsageKey(usageRange, scopeFilter),
    enabled: queriesEnabled,
    queryFn: ({ signal }) =>
      fetchUsageLedger(api, { range: usageRange, scope: scopeFilter, signal }),
  });

  const budgetQuery = useQuery({
    queryKey: BILLING_BUDGET_KEY,
    enabled: queriesEnabled,
    queryFn: ({ signal }) => fetchBillingBudget(api, signal),
  });

  const invoicesQuery = useQuery({
    queryKey: BILLING_INVOICES_KEY,
    enabled: queriesEnabled,
    queryFn: ({ signal }) => fetchInvoices(api, signal),
  });

  const priceListQuery = useQuery({
    queryKey: BILLING_PRICELIST_KEY,
    enabled: queriesEnabled,
    queryFn: ({ signal }) => fetchPriceListOptional(api, signal),
  });

  const persistedBudget = budgetQuery.data?.budget ?? null;
  const persistedBudgetKey =
    budgetQuery.data === undefined ? null : budgetConfigKey(accountId, persistedBudget);

  function applyBudgetHydration(
    targetAccountId: string,
    budget: BillingBudgetResponse['budget'],
  ) {
    if (budget) {
      setBudgetLimitUsd(formatMicrosForInput(budget.monthly_limit_micros));
      setBudgetAlertPct(String(budget.alert_threshold_pct));
      setBudgetHardStop(budget.hard_stop_enabled);
      setHydratedBudgetVersion(budget.version);
    } else {
      setBudgetLimitUsd('');
      setBudgetAlertPct('80');
      setBudgetHardStop(false);
      setHydratedBudgetVersion(0);
    }
    setHydratedBudgetKey(budgetConfigKey(targetAccountId, budget));
  }

  useEffect(() => {
    conflictRecoverySeqRef.current += 1;
    setRecoveringBudgetConflict(false);
    setIsBudgetDirty(false);
    setHydratedBudgetKey(null);
    setHydratedBudgetVersion(0);
  }, [accountId]);

  useEffect(() => {
    if (recoveringBudgetConflict) return;
    if (budgetQuery.isError) return;
    if (persistedBudgetKey === null) return;
    if (isBudgetDirty) return;
    if (hydratedBudgetKey === persistedBudgetKey) return;
    applyBudgetHydration(accountId, persistedBudget);
  }, [
    accountId,
    budgetQuery.isError,
    persistedBudgetKey,
    persistedBudget,
    isBudgetDirty,
    hydratedBudgetKey,
    recoveringBudgetConflict,
  ]);

  const checkoutMutation = useMutation({
    mutationFn: async () => {
      const origin = typeof window !== 'undefined' ? window.location.origin : 'https://hugo.localtest.me';
      return createCreditCheckout(api, {
        amount_micros: Math.round(topUpUsd * 1_000_000),
        currency: 'usd',
        success_url: `${origin}/portal/billing?checkout=success`,
        cancel_url: `${origin}/portal/billing?checkout=cancel`,
      });
    },
    onSuccess: (session) => {
      setCheckoutSession(session);
      onCheckoutOpen?.(session);
      setNotice({
        tone: 'ok',
        label: 'Checkout ready',
        message: `Created ${formatMicrosUsd(session.amount_micros)} credit top-up checkout session (${session.id}).`,
      });
    },
    onError: (err) => {
      setNotice({
        tone: 'error',
        label: 'Checkout failed',
        message: err instanceof Error ? err.message : 'Unable to start credit checkout.',
      });
    },
  });

  const budgetReady =
    !budgetQuery.isPending &&
    !budgetQuery.isError &&
    !recoveringBudgetConflict &&
    hydratedBudgetKey !== null;
  const activeBudget = budgetQuery.data?.budget ?? null;

  const budgetMutation = useMutation({
    onMutate: () => ({ submittedAccountId: accountIdRef.current }),
    mutationFn: async () => {
      if (!budgetReady) {
        throw new Error('Wait for the current monthly budget to load before saving.');
      }
      const trimmedUsd = budgetLimitUsd.trim();
      if (trimmedUsd === '') {
        throw new Error('Enter a monthly USD budget before saving.');
      }
      const parsedUsd = Number(trimmedUsd);
      if (!Number.isFinite(parsedUsd) || parsedUsd < 0) {
        throw new Error('Monthly limit must be a non-negative USD amount.');
      }
      if (parsedUsd === 0 && budgetHardStop) {
        throw new Error(
          'Monthly limit must be greater than $0.00 when hard stop is enabled (a $0 limit blocks all HuGo Cloud inference).',
        );
      }
      const trimmedAlert = budgetAlertPct.trim();
      const parsedAlert = Number(trimmedAlert);
      if (
        trimmedAlert === '' ||
        !Number.isFinite(parsedAlert) ||
        parsedAlert < 1 ||
        parsedAlert > 100
      ) {
        throw new Error('Alert threshold must be between 1 and 100%.');
      }
      return saveBillingBudget(api, {
        monthly_limit_micros: Math.round(parsedUsd * 1_000_000),
        alert_threshold_pct: Math.round(parsedAlert),
        hard_stop_enabled: budgetHardStop,
        base_version: hydratedBudgetVersion,
      });
    },
    onSuccess: (saved, _variables, context) => {
      const targetAccountId = context?.submittedAccountId ?? accountIdRef.current;
      if (accountIdRef.current !== targetAccountId) return;
      conflictRecoverySeqRef.current += 1;
      setRecoveringBudgetConflict(false);
      setIsBudgetDirty(false);
      applyBudgetHydration(targetAccountId, saved);
      queryClient.setQueryData<BillingBudgetResponse | null>(BILLING_BUDGET_KEY, (prev) =>
        prev ? { ...prev, budget: saved } : prev,
      );
      void queryClient.invalidateQueries({ queryKey: BILLING_BUDGET_KEY });
      void queryClient.invalidateQueries({ queryKey: BILLING_BALANCE_KEY });
      setNotice({
        tone: 'ok',
        label: 'Budget saved',
        message: `Monthly HuGo Cloud spend cap set to ${formatMicrosUsd(saved.monthly_limit_micros)} (alert at ${saved.alert_threshold_pct}%, hard stop ${saved.hard_stop_enabled ? 'on' : 'off'}).`,
      });
    },
    onError: (err, _variables, context) => {
      const expectedAccountId = context?.submittedAccountId ?? accountIdRef.current;
      if (accountIdRef.current !== expectedAccountId) return;
      if (err instanceof BillingApiError && err.status === 409) {
        const seq = ++conflictRecoverySeqRef.current;
        setRecoveringBudgetConflict(true);
        setNotice({
          tone: 'error',
          label: 'Budget save failed',
          message: err.message,
        });
        const handleRefreshFailure = (refreshErr: unknown) => {
          if (
            !isMountedRef.current ||
            conflictRecoverySeqRef.current !== seq ||
            accountIdRef.current !== expectedAccountId
          ) {
            return;
          }
          setHydratedBudgetKey(null);
          setIsBudgetDirty(false);
          setRecoveringBudgetConflict(false);
          setNotice({
            tone: 'error',
            label: 'Budget refresh failed',
            message:
              refreshErr instanceof Error
                ? `${refreshErr.message} Retry loading the monthly budget before saving again.`
                : 'Unable to refresh the latest monthly budget after conflict. Retry loading before saving again.',
          });
        };
        void budgetQuery
          .refetch()
          .then((refreshed) => {
            if (
              !isMountedRef.current ||
              conflictRecoverySeqRef.current !== seq ||
              accountIdRef.current !== expectedAccountId
            ) {
              return;
            }
            if (refreshed.isError || refreshed.data === undefined) {
              handleRefreshFailure(refreshed.error);
              return;
            }
            applyBudgetHydration(expectedAccountId, refreshed.data?.budget ?? null);
            setIsBudgetDirty(false);
            setRecoveringBudgetConflict(false);
          })
          .catch(handleRefreshFailure);
        return;
      }
      setNotice({
        tone: 'error',
        label: 'Budget save failed',
        message: err instanceof Error ? err.message : 'Unable to save monthly budget.',
      });
    },
  });

  const exportMutation = useMutation({
    mutationFn: async () => {
      const res = await exportUsageLedger(api, {
        format: exportFormat,
        range: usageRange,
        scope: scopeFilter,
      });
      if (onExportDownload) {
        onExportDownload(res);
      } else {
        triggerBillingDownload(res);
      }
      return res;
    },
    onSuccess: (res) => {
      setNotice({
        tone: 'ok',
        label: 'Usage exported',
        message: `Downloaded ${res.filename} (${res.rowCount} rows, ${res.format.toUpperCase()}).`,
      });
    },
    onError: (err) => {
      setNotice({
        tone: 'error',
        label: 'Export failed',
        message: err instanceof Error ? err.message : 'Unable to export usage ledger.',
      });
    },
  });

  const handleSaveBudget = (event: FormEvent) => {
    event.preventDefault();
    budgetMutation.mutate();
  };

  const handleRetryAll = () => {
    void Promise.all([
      balanceQuery.refetch(),
      summaryQuery.refetch(),
      usageQuery.refetch(),
      budgetQuery.refetch(),
      invoicesQuery.refetch(),
    ]);
  };

  if (forcedState === undefined && permissionsLoaded && !canReadBilling) {
    return (
      <section data-testid="screen-portal-billing" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view billing and usage (missing billing:read)."
          />
        </div>
      </section>
    );
  }

  const balance = balanceQuery.data;
  const summary = summaryQuery.data;
  const usageItems = usageQuery.data?.items ?? [];
  const invoices = invoicesQuery.data ?? [];
  const priceList = priceListQuery.data ?? [];

  const primaryError = balanceQuery.error ?? summaryQuery.error ?? usageQuery.error;
  const isInitialLoading =
    !permissionsLoaded || balanceQuery.isPending || summaryQuery.isPending || usageQuery.isPending;

  const isDefaultUnfilteredView = scopeFilter === 'all' && usageRange === '30d';
  const isEmptyBilling =
    isDefaultUnfilteredView &&
    balance !== undefined &&
    balance.balance_micros === 0 &&
    (summary?.total_events ?? 0) === 0 &&
    usageItems.length === 0 &&
    invoices.length === 0;

  const resolvedState: ScreenLifecycleState = (() => {
    if (forcedState !== undefined) return forcedState;
    if (!online) return 'offline';
    if (isInitialLoading) return 'loading';
    if (balanceQuery.isError || summaryQuery.isError || usageQuery.isError) return 'error';
    if (isEmptyBilling) return 'empty';
    return 'ready';
  })();

  const statusPillMeta: { tone: StatusTone; label: string } = (() => {
    switch (resolvedState) {
      case 'loading':
        return { tone: 'info', label: 'Loading' };
      case 'offline':
        return { tone: 'warn', label: 'Offline' };
      case 'error':
        return { tone: 'error', label: 'Error' };
      case 'empty':
        return { tone: 'idle', label: 'No usage yet' };
      case 'ready':
        return { tone: 'ok', label: 'Active' };
      default: {
        const _exhaustive: never = resolvedState;
        return _exhaustive;
      }
    }
  })();

  return (
    <section data-testid="screen-portal-billing" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Billing and usage</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Prepaid HuGo Cloud credits, CR-012 token &amp; SKU breakdowns, BYOK/Local $0 Cloud separation, monthly budgets, and invoices.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            tone={statusPillMeta.tone}
            label={statusPillMeta.label}
            data-testid="billing-status-pill"
          />
          <PermissionGate require={{ obj: 'billing', act: 'admin' }}>
            <label className="sr-only" htmlFor="billing-topup-amount">
              Credit top-up amount
            </label>
            <select
              id="billing-topup-amount"
              data-testid="billing-topup-amount"
              value={topUpUsd}
              onChange={(e) => setTopUpUsd(Number(e.target.value))}
              className="hugo-focus-ring border px-3.5 py-2 text-xs"
              style={{
                backgroundColor: 'var(--hugo-fill-control)',
                borderColor: 'var(--hugo-fill-border-strong)',
                color: 'var(--hugo-ink-primary)',
                borderRadius: 'var(--hugo-radius-md)',
              }}
            >
              <option value={10}>$10 credit</option>
              <option value={25}>$25 credit</option>
              <option value={50}>$50 credit</option>
              <option value={100}>$100 credit</option>
            </select>
            <Button
              type="button"
              data-testid="billing-buy"
              disabled={!online || !canAdminBilling || checkoutMutation.isPending}
              onClick={() => checkoutMutation.mutate()}
            >
              {checkoutMutation.isPending ? 'Opening checkout…' : 'Buy credits'}
            </Button>
          </PermissionGate>
        </div>
      </header>

      {notice && (
        <Card data-testid="billing-notice" role="status">
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <StatusPill tone={notice.tone} label={notice.label} />
            <span>{notice.message}</span>
          </div>
        </Card>
      )}

      {checkoutSession && (
        <Card data-testid="billing-checkout-banner" role="status">
          <div className="flex flex-wrap items-center justify-between gap-3 text-sm">
            <div className="flex flex-wrap items-center gap-2">
              <StatusPill tone="info" label="Checkout open" />
              <span>
                Session <code className="font-mono text-xs">{checkoutSession.id}</code> for{' '}
                <strong>{formatMicrosUsd(checkoutSession.amount_micros)}</strong>
              </span>
            </div>
            <a
              href={checkoutSession.url}
              target="_blank"
              rel="noreferrer"
              data-testid="billing-checkout-link"
              className="underline"
              style={{ color: 'var(--hugo-ink-accent)' }}
            >
              Continue to hosted checkout
            </a>
          </div>
        </Card>
      )}

      <ScreenState
        state={resolvedState}
        emptyTitle="No billing activity recorded"
        emptyDescription="Top up HuGo Cloud credits or run a bot turn to see itemized token and SKU usage."
        errorMessage={
          primaryError instanceof Error ? primaryError.message : 'Unable to load billing data.'
        }
        onRetry={handleRetryAll}
        retryTestId="billing-retry"
      >
        {resolvedState === 'offline' ? (
          <div className="pt-2">
            <Button type="button" size="sm" data-testid="billing-retry" onClick={handleRetryAll}>
              Retry connection
            </Button>
          </div>
        ) : (
          <div className="space-y-4">
            {/* Summary KPI Cards: Credit Balance + Cloud Billed vs BYOK/Local ($0 Cloud) */}
            <div className="grid grid-cols-1 gap-4 md:grid-cols-4">
              <Card data-testid="billing-card-balance">
                <CardHeader>
                  <div className="flex items-center justify-between gap-2">
                    <CardTitle>Available Credit</CardTitle>
                    <StatusPill tone="ok" label="Prepaid" />
                  </div>
                  <CardDescription className="font-mono text-lg font-semibold">
                    {formatMicrosUsd(balance?.available_micros)}
                  </CardDescription>
                </CardHeader>
                <CardContent>
                  <p className="m-0 font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Balance {formatMicrosUsd(balance?.balance_micros)} · Reserved{' '}
                    {formatMicrosUsd(balance?.reserved_micros)}
                  </p>
                </CardContent>
              </Card>

              <Card data-testid="billing-card-cloud-billed">
                <CardHeader>
                  <div className="flex items-center justify-between gap-2">
                    <CardTitle>HuGo Cloud (Billed)</CardTitle>
                    <StatusPill tone="info" label="Cloud billed" />
                  </div>
                  <CardDescription className="font-mono text-lg font-semibold">
                    {formatMicrosUsd(summary?.cloud_billed_micros)}
                  </CardDescription>
                </CardHeader>
                <CardContent>
                  <p className="m-0 font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Month-to-date: {formatMicrosUsd(balance?.monthly_cloud_spend_micros)}
                  </p>
                </CardContent>
              </Card>

              <Card data-testid="billing-card-byok-local">
                <CardHeader>
                  <div className="flex items-center justify-between gap-2">
                    <CardTitle>BYOK / Local ($0 Cloud)</CardTitle>
                    <StatusPill tone="ok" label="$0 Cloud" />
                  </div>
                  <CardDescription className="font-mono text-lg font-semibold">
                    $0.00
                  </CardDescription>
                </CardHeader>
                <CardContent>
                  <p className="m-0 font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Est. provider ref {formatMicrosUsd(summary?.byok_estimated_micros)} · Local events{' '}
                    {summary?.local_events ?? 0}
                  </p>
                </CardContent>
              </Card>

              <Card data-testid="billing-card-tokens">
                <CardHeader>
                  <div className="flex items-center justify-between gap-2">
                    <CardTitle>Total Tokens</CardTitle>
                    <StatusPill tone="info" label={`${summary?.total_events ?? 0} events`} />
                  </div>
                  <CardDescription className="font-mono text-lg font-semibold">
                    {formatTokenCount(summary?.total_tokens.total_tokens)}
                  </CardDescription>
                </CardHeader>
                <CardContent>
                  <p className="m-0 font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Cache hits {formatTokenCount(summary?.total_tokens.cache_read_tokens)} · Reasoning{' '}
                    {formatTokenCount(summary?.total_tokens.reasoning_tokens)}
                  </p>
                </CardContent>
              </Card>
            </div>

            {/* CR-012 Filter Bar: Scope Filter + Group By + Date Range + Export */}
            <Card>
              <CardHeader>
                <CardTitle>Usage filters &amp; export</CardTitle>
                <CardDescription>
                  Slice by billing scope, aggregation dimension, and time window; export filtered usage ledger as CSV or JSON.
                </CardDescription>
              </CardHeader>
              <CardContent>
                <div className="flex flex-wrap items-end gap-3">
                  <div className="flex flex-col gap-1">
                    <label
                      htmlFor="billing-scope-filter"
                      style={{
                        color: 'var(--hugo-ink-secondary)',
                        fontSize: 'var(--hugo-type-caption-size)',
                      }}
                    >
                      Billing scope
                    </label>
                    <select
                      id="billing-scope-filter"
                      data-testid="billing-scope-filter"
                      value={scopeFilter}
                      onChange={(e) => setScopeFilter(e.target.value as BillingScopeFilter)}
                      className="hugo-focus-ring border px-3 py-2 text-sm"
                      style={{
                        backgroundColor: 'var(--hugo-fill-control)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        color: 'var(--hugo-ink-primary)',
                        borderRadius: 'var(--hugo-radius-md)',
                      }}
                    >
                      <option value="all">All</option>
                      <option value="hugo_cloud">HuGo Cloud (Billed)</option>
                      <option value="byok_local">BYOK / Local ($0 Cloud)</option>
                    </select>
                  </div>

                  <div className="flex flex-col gap-1">
                    <label
                      htmlFor="usage-group-by"
                      style={{
                        color: 'var(--hugo-ink-secondary)',
                        fontSize: 'var(--hugo-type-caption-size)',
                      }}
                    >
                      Group by
                    </label>
                    <select
                      id="usage-group-by"
                      data-testid="usage-group-by"
                      value={groupBy}
                      onChange={(e) => setGroupBy(e.target.value as BillingGroupBy)}
                      className="hugo-focus-ring border px-3 py-2 text-sm"
                      style={{
                        backgroundColor: 'var(--hugo-fill-control)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        color: 'var(--hugo-ink-primary)',
                        borderRadius: 'var(--hugo-radius-md)',
                      }}
                    >
                      <option value="model">Model / SKU</option>
                      <option value="call_kind">Call Kind</option>
                      <option value="kind">Capability</option>
                      <option value="bot">Bot</option>
                      <option value="run">Run</option>
                      <option value="day">Day</option>
                    </select>
                  </div>

                  <div className="flex flex-col gap-1">
                    <label
                      htmlFor="usage-range"
                      style={{
                        color: 'var(--hugo-ink-secondary)',
                        fontSize: 'var(--hugo-type-caption-size)',
                      }}
                    >
                      Date range
                    </label>
                    <select
                      id="usage-range"
                      data-testid="usage-range"
                      value={usageRange}
                      onChange={(e) => setUsageRange(e.target.value as UsageRangePreset)}
                      className="hugo-focus-ring border px-3 py-2 text-sm"
                      style={{
                        backgroundColor: 'var(--hugo-fill-control)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        color: 'var(--hugo-ink-primary)',
                        borderRadius: 'var(--hugo-radius-md)',
                      }}
                    >
                      <option value="7d">Last 7 days</option>
                      <option value="30d">Last 30 days</option>
                      <option value="90d">Last 90 days</option>
                      <option value="mtd">Month to date</option>
                    </select>
                  </div>

                  <div className="flex flex-col gap-1">
                    <label
                      htmlFor="billing-export-format"
                      style={{
                        color: 'var(--hugo-ink-secondary)',
                        fontSize: 'var(--hugo-type-caption-size)',
                      }}
                    >
                      Export format
                    </label>
                    <select
                      id="billing-export-format"
                      data-testid="billing-export-format"
                      value={exportFormat}
                      onChange={(e) => setExportFormat(e.target.value as BillingExportFormat)}
                      className="hugo-focus-ring border px-3 py-2 text-sm"
                      style={{
                        backgroundColor: 'var(--hugo-fill-control)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        color: 'var(--hugo-ink-primary)',
                        borderRadius: 'var(--hugo-radius-md)',
                      }}
                    >
                      <option value="csv">CSV</option>
                      <option value="json">JSON</option>
                    </select>
                  </div>

                    <Button
                      type="button"
                      variant="default"
                      data-testid="usage-export"
                    disabled={!online || exportMutation.isPending}
                    onClick={() => exportMutation.mutate()}
                  >
                    {exportMutation.isPending
                      ? 'Exporting…'
                      : `Export ${exportFormat.toUpperCase()}`}
                  </Button>
                </div>
              </CardContent>
            </Card>

            {/* Grouped Breakdown Table (CR-012 full token buckets) */}
            <Card>
              <CardHeader>
                <CardTitle>Grouped usage breakdown ({groupBy})</CardTitle>
                <CardDescription>
                  Aggregated uncached input, cached read, cache write, output, reasoning, total tokens, HuGo Cloud billed charges, and BYOK estimated reference cost.
                </CardDescription>
              </CardHeader>
              <CardContent>
                <div className="overflow-x-auto">
                  <table
                    data-testid="billing-summary-table"
                    aria-label="Grouped usage breakdown"
                    className="min-w-full border-collapse text-left text-xs"
                  >
                    <thead>
                      <tr
                        className="border-b uppercase tracking-wide"
                        style={{
                          borderColor: 'var(--hugo-fill-border)',
                          color: 'var(--hugo-ink-secondary)',
                        }}
                      >
                        <th className="px-2.5 py-2">Group</th>
                        <th className="px-2.5 py-2">Scope</th>
                        <th className="px-2.5 py-2 text-right">Events</th>
                        <th className="px-2.5 py-2 text-right">Uncached In</th>
                        <th className="px-2.5 py-2 text-right">Cache Read</th>
                        <th className="px-2.5 py-2 text-right">Cache Write</th>
                        <th className="px-2.5 py-2 text-right">Output</th>
                        <th className="px-2.5 py-2 text-right">Reasoning</th>
                        <th className="px-2.5 py-2 text-right">Total Tokens</th>
                        <th className="px-2.5 py-2 text-right">Cloud Billed</th>
                        <th className="px-2.5 py-2 text-right">Est. Provider Ref</th>
                      </tr>
                    </thead>
                    <tbody>
                      {(summary?.groups ?? []).map((grp) => {
                        const badge = hostedByBadge(grp.hosted_by ?? grp.billing_mode ?? 'all');
                        return (
                          <tr
                            key={`${grp.key}-${grp.hosted_by ?? 'mixed'}`}
                            data-testid={`summary-row-${grp.key}`}
                            className="border-b"
                            style={{ borderColor: 'var(--hugo-fill-border)' }}
                          >
                            <td className="px-2.5 py-2 font-medium">
                              <EntityLabel id={grp.key} displayName={grp.key} />
                            </td>
                            <td className="px-2.5 py-2">
                              <StatusPill tone={badge.tone} label={badge.label} />
                            </td>
                            <td className="px-2.5 py-2 text-right font-mono">{grp.event_count}</td>
                            <td className="px-2.5 py-2 text-right font-mono">
                              {formatTokenCount(grp.tokens.uncached_input_tokens)}
                            </td>
                            <td className="px-2.5 py-2 text-right font-mono">
                              {formatTokenCount(grp.tokens.cache_read_tokens)}
                            </td>
                            <td className="px-2.5 py-2 text-right font-mono">
                              {formatTokenCount(grp.tokens.cache_write_tokens)}
                            </td>
                            <td className="px-2.5 py-2 text-right font-mono">
                              {formatTokenCount(grp.tokens.output_tokens)}
                            </td>
                            <td className="px-2.5 py-2 text-right font-mono">
                              {formatTokenCount(grp.tokens.reasoning_tokens)}
                            </td>
                            <td className="px-2.5 py-2 text-right font-mono font-semibold">
                              {formatTokenCount(grp.tokens.total_tokens)}
                            </td>
                            <td className="px-2.5 py-2 text-right font-mono font-semibold">
                              {formatMicrosUsd(grp.billed_cost_micros)}
                            </td>
                            <td
                              className="px-2.5 py-2 text-right font-mono"
                              style={{ color: 'var(--hugo-ink-secondary)' }}
                            >
                              {formatMicrosUsd(grp.estimated_provider_cost_micros)}
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              </CardContent>
            </Card>

            {/* Itemized Usage Ledger */}
            <Card>
              <CardHeader>
                <CardTitle>Itemized usage ledger</CardTitle>
                <CardDescription>
                  Individual model and resource events tagged by call kind, capability, model/SKU, and billing source.
                </CardDescription>
              </CardHeader>
              <CardContent>
                <div className="overflow-x-auto">
                  <table
                    data-testid="billing-usage-table"
                    aria-label="Itemized usage ledger"
                    className="min-w-full border-collapse text-left text-xs"
                  >
                    <thead>
                      <tr
                        className="border-b uppercase tracking-wide"
                        style={{
                          borderColor: 'var(--hugo-fill-border)',
                          color: 'var(--hugo-ink-secondary)',
                        }}
                      >
                        <th className="px-2.5 py-2">Timestamp</th>
                        <th className="px-2.5 py-2">Scope</th>
                        <th className="px-2.5 py-2">Call / Kind</th>
                        <th className="px-2.5 py-2">Model / SKU</th>
                        <th className="px-2.5 py-2 text-right">Uncached</th>
                        <th className="px-2.5 py-2 text-right">Cache R/W</th>
                        <th className="px-2.5 py-2 text-right">Out / Reason</th>
                        <th className="px-2.5 py-2 text-right">Total</th>
                        <th className="px-2.5 py-2 text-right">Cloud Billed</th>
                        <th className="px-2.5 py-2 text-right">Provider Ref</th>
                      </tr>
                    </thead>
                    <tbody>
                      {usageItems.length === 0 ? (
                        <tr data-testid="billing-usage-empty">
                          <td
                            colSpan={10}
                            className="px-2.5 py-6 text-center"
                            style={{ color: 'var(--hugo-ink-muted)' }}
                          >
                            No usage events recorded in this scope and window.
                          </td>
                        </tr>
                      ) : (
                        usageItems.map((item) => {
                          const badge = hostedByBadge(item.hosted_by);
                          return (
                            <tr
                              key={item.id}
                              data-testid={`usage-row-${item.id}`}
                              className="border-b"
                              style={{ borderColor: 'var(--hugo-fill-border)' }}
                            >
                              <td className="whitespace-nowrap px-2.5 py-2 font-mono">{item.at}</td>
                              <td className="px-2.5 py-2">
                                <StatusPill tone={badge.tone} label={badge.label} />
                              </td>
                              <td className="px-2.5 py-2 font-mono">
                                {item.call_kind} · {item.kind}
                              </td>
                              <td className="px-2.5 py-2 font-mono">
                                {item.model ?? item.sku ?? item.provider}
                              </td>
                              <td className="px-2.5 py-2 text-right font-mono">
                                {formatTokenCount(item.tokens.uncached_input_tokens)}
                              </td>
                              <td className="px-2.5 py-2 text-right font-mono">
                                {formatTokenCount(item.tokens.cache_read_tokens)} /{' '}
                                {formatTokenCount(item.tokens.cache_write_tokens)}
                              </td>
                              <td className="px-2.5 py-2 text-right font-mono">
                                {formatTokenCount(item.tokens.output_tokens)} /{' '}
                                {formatTokenCount(item.tokens.reasoning_tokens)}
                              </td>
                              <td className="px-2.5 py-2 text-right font-mono font-semibold">
                                {formatTokenCount(item.tokens.total_tokens)}
                              </td>
                              <td className="px-2.5 py-2 text-right font-mono font-semibold">
                                {formatMicrosUsd(item.billed_cost_micros)}
                              </td>
                              <td
                                className="px-2.5 py-2 text-right font-mono"
                                style={{ color: 'var(--hugo-ink-secondary)' }}
                              >
                                {formatMicrosUsd(item.estimated_provider_cost_micros)}
                              </td>
                            </tr>
                          );
                        })
                      )}
                    </tbody>
                  </table>
                </div>
              </CardContent>
            </Card>

            {/* Monthly Spend Budget Editor + Invoices */}
            <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
              <Card data-testid="billing-budget-card">
                <CardHeader>
                  <div className="flex items-center justify-between gap-2">
                    <CardTitle>Monthly HuGo Cloud spend budget</CardTitle>
                    <StatusPill
                      tone={
                        budgetQuery.isError
                          ? 'error'
                          : budgetQuery.isPending
                            ? 'info'
                            : !activeBudget
                              ? 'idle'
                              : budgetHardStop
                                ? 'warn'
                                : 'info'
                      }
                      label={
                        budgetQuery.isError
                          ? 'Error'
                          : budgetQuery.isPending
                            ? 'Loading'
                            : !activeBudget
                              ? 'Not configured'
                              : budgetHardStop
                                ? 'Hard stop on'
                                : 'Soft alert only'
                      }
                      data-testid="billing-budget-status"
                    />
                  </div>
                  <CardDescription>
                    Applies exclusively to HuGo Cloud billed spend ({budgetQuery.data?.period ?? 'current UTC month'}). BYOK and local calls are never blocked.
                  </CardDescription>
                </CardHeader>
                <CardContent className="space-y-3">
                  <p className="m-0 font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Current month HuGo Cloud spend:{' '}
                    <strong>
                      {formatMicrosUsd(
                        budgetQuery.data?.monthly_cloud_spend_micros ??
                          balance?.monthly_cloud_spend_micros,
                      )}
                    </strong>
                  </p>
                  {budgetQuery.isError ? (
                    <div className="space-y-2 text-xs" data-testid="billing-budget-error" role="alert">
                      <p className="m-0" style={{ color: 'var(--hugo-status-error)' }}>
                        {budgetQuery.error instanceof Error
                          ? budgetQuery.error.message
                          : 'Unable to load monthly budget.'}
                      </p>
                      <Button
                        type="button"
                        size="sm"
                        data-testid="billing-budget-retry"
                        onClick={() => void budgetQuery.refetch()}
                      >
                        Retry budget
                      </Button>
                    </div>
                  ) : (
                    <PermissionGate
                      require={{ obj: 'billing', act: 'admin' }}
                      fallback={
                        <p
                          className="m-0 text-xs"
                          data-testid="billing-budget-readonly"
                          style={{ color: 'var(--hugo-ink-secondary)' }}
                        >
                          {budgetQuery.isPending
                            ? 'Loading monthly budget…'
                            : activeBudget
                              ? `Limit: ${formatMicrosUsd(activeBudget.monthly_limit_micros)}/mo · Alert at ${activeBudget.alert_threshold_pct}% (editing requires billing:admin).`
                              : 'No budget configured (editing requires billing:admin).'}
                        </p>
                      }
                    >
                      {!budgetQuery.isPending && !activeBudget && (
                        <p
                          className="m-0 text-xs"
                          data-testid="billing-budget-unconfigured"
                          style={{ color: 'var(--hugo-ink-secondary)' }}
                        >
                          No budget configured yet. Enter a monthly USD limit to enable alerts or a hard stop.
                        </p>
                      )}
                      <form onSubmit={handleSaveBudget} noValidate className="space-y-3">
                        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                          <div className="flex flex-col gap-1">
                            <label
                              htmlFor="budget-limit-input"
                              style={{
                                color: 'var(--hugo-ink-secondary)',
                                fontSize: 'var(--hugo-type-caption-size)',
                              }}
                            >
                              Monthly limit (USD)
                            </label>
                            <Input
                              id="budget-limit-input"
                              type="number"
                              min={budgetHardStop ? 0.01 : 0}
                              step="any"
                              placeholder="No budget configured"
                              data-testid="budget-limit-input"
                              disabled={!budgetReady}
                              value={budgetLimitUsd}
                              onChange={(e) => {
                                setBudgetLimitUsd(e.target.value);
                                setIsBudgetDirty(true);
                              }}
                            />
                          </div>
                          <div className="flex flex-col gap-1">
                            <label
                              htmlFor="budget-threshold-input"
                              style={{
                                color: 'var(--hugo-ink-secondary)',
                                fontSize: 'var(--hugo-type-caption-size)',
                              }}
                            >
                              Alert threshold (%)
                            </label>
                            <Input
                              id="budget-threshold-input"
                              type="number"
                              min={1}
                              max={100}
                              step={1}
                              data-testid="budget-threshold-input"
                              disabled={!budgetReady}
                              value={budgetAlertPct}
                              onChange={(e) => {
                                setBudgetAlertPct(e.target.value);
                                setIsBudgetDirty(true);
                              }}
                            />
                          </div>
                        </div>
                        <Switch
                          label="Enforce HTTP 402 hard stop on HuGo Cloud spend cap"
                          data-testid="budget-hard-stop-toggle"
                          disabled={!budgetReady}
                          checked={budgetHardStop}
                          onCheckedChange={(checked) => {
                            setBudgetHardStop(checked);
                            setIsBudgetDirty(true);
                          }}
                        />
                        <Button
                          type="submit"
                          data-testid="budget-save"
                          disabled={
                            !online ||
                            !canAdminBilling ||
                            !budgetReady ||
                            budgetMutation.isPending
                          }
                        >
                          {budgetMutation.isPending ? 'Saving budget…' : 'Save monthly budget'}
                        </Button>
                      </form>
                    </PermissionGate>
                  )}
                </CardContent>
              </Card>

              <Card data-testid="billing-invoices-card">
                <CardHeader>
                  <CardTitle>Invoices</CardTitle>
                  <CardDescription>
                    Tenant invoices ordered newest first. Open any invoice to inspect billing period and receipt reference.
                  </CardDescription>
                </CardHeader>
                <CardContent>
                  {invoices.length === 0 ? (
                    <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      No invoices issued yet.
                    </p>
                  ) : (
                    <table
                      data-testid="billing-invoices-table"
                      aria-label="Billing invoices"
                      className="min-w-full border-collapse text-left text-xs"
                    >
                      <thead>
                        <tr
                          className="border-b uppercase tracking-wide"
                          style={{
                            borderColor: 'var(--hugo-fill-border)',
                            color: 'var(--hugo-ink-secondary)',
                          }}
                        >
                          <th className="px-2 py-2">Period</th>
                          <th className="px-2 py-2">Status</th>
                          <th className="px-2 py-2 text-right">Total</th>
                          <th className="px-2 py-2 text-right">Action</th>
                        </tr>
                      </thead>
                      <tbody>
                        {invoices.map((inv, idx) => {
                          const badge = invoiceStatusBadge(inv.status);
                          return (
                            <tr
                              key={inv.id}
                              data-testid={`invoice-row-${inv.id}`}
                              className="border-b"
                              style={{ borderColor: 'var(--hugo-fill-border)' }}
                            >
                              <td className="px-2 py-2 font-mono">
                                {inv.period_start.slice(0, 10)} → {inv.period_end.slice(0, 10)}
                              </td>
                              <td className="px-2 py-2">
                                <StatusPill tone={badge.tone} label={badge.label} />
                              </td>
                              <td className="px-2 py-2 text-right font-mono font-semibold">
                                {formatMicrosUsd(inv.total_micros)}
                              </td>
                              <td className="px-2 py-2 text-right">
                                <Button
                                  type="button"
                                  variant="default"
                                  size="sm"
                                  data-testid={idx === 0 ? 'invoice-open' : `invoice-open-${inv.id}`}
                                  onClick={() => setSelectedInvoice(inv)}
                                >
                                  Open invoice
                                </Button>
                              </td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  )}
                </CardContent>
              </Card>
            </div>

            {/* Org-wide Per-User Monthly Budget (CR-035) */}
            <PerUserBudgetSection
              enabled={queriesEnabled}
              onNotice={(n) => setNotice(n)}
            />

            {priceList.length > 0 && (
              <Card>
                <CollapsibleRoot>
                  <CollapsibleTrigger data-testid="billing-pricelist-toggle">
                    Effective HuGo Cloud rate card ({priceList.length} active SKUs)
                  </CollapsibleTrigger>
                  <CollapsiblePanel>
                    <div className="mt-3 overflow-x-auto">
                      <table className="min-w-full border-collapse text-left text-xs">
                        <thead>
                          <tr
                            className="border-b uppercase tracking-wide"
                            style={{
                              borderColor: 'var(--hugo-fill-border)',
                              color: 'var(--hugo-ink-secondary)',
                            }}
                          >
                            <th className="px-2 py-1.5">Model / SKU</th>
                            <th className="px-2 py-1.5">Kind</th>
                            <th className="px-2 py-1.5">Provider</th>
                            <th className="px-2 py-1.5 text-right">Input / 1M</th>
                            <th className="px-2 py-1.5 text-right">Cache Read / 1M</th>
                            <th className="px-2 py-1.5 text-right">Output / 1M</th>
                          </tr>
                        </thead>
                        <tbody>
                          {priceList.map((sku) => (
                            <tr
                              key={`${sku.model}-${sku.rate_card_version}`}
                              className="border-b"
                              style={{ borderColor: 'var(--hugo-fill-border)' }}
                            >
                              <td className="px-2 py-1.5 font-mono">{sku.model}</td>
                              <td className="px-2 py-1.5 font-mono">{sku.sku_kind}</td>
                              <td className="px-2 py-1.5">{sku.provider}</td>
                              <td className="px-2 py-1.5 text-right font-mono">
                                {formatMicrosUsd(sku.input_per_mtok_micros)}
                              </td>
                              <td className="px-2 py-1.5 text-right font-mono">
                                {formatMicrosUsd(sku.cache_read_per_mtok_micros)}
                              </td>
                              <td className="px-2 py-1.5 text-right font-mono">
                                {formatMicrosUsd(sku.output_per_mtok_micros)}
                              </td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  </CollapsiblePanel>
                </CollapsibleRoot>
              </Card>
            )}
          </div>
        )}
      </ScreenState>

      <DialogRoot
        open={selectedInvoice !== null}
        onOpenChange={(open) => {
          if (!open) setSelectedInvoice(null);
        }}
      >
        <DialogContent
          title={selectedInvoice ? `Invoice ${selectedInvoice.id}` : 'Invoice'}
          description="Tenant billing statement details"
          data-testid="billing-invoice-dialog"
        >
          {selectedInvoice && (
            <div className="space-y-3 text-sm">
              <dl className="m-0 space-y-2">
                <div className="flex justify-between gap-4">
                  <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Invoice ID</dt>
                  <dd className="m-0 font-mono text-xs">{selectedInvoice.id}</dd>
                </div>
                <div className="flex justify-between gap-4">
                  <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Billing period</dt>
                  <dd className="m-0 font-mono text-xs">
                    {selectedInvoice.period_start} → {selectedInvoice.period_end}
                  </dd>
                </div>
                <div className="flex justify-between gap-4">
                  <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Total</dt>
                  <dd className="m-0 font-mono font-semibold">
                    {formatMicrosUsd(selectedInvoice.total_micros)}
                  </dd>
                </div>
                <div className="flex justify-between gap-4">
                  <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Status</dt>
                  <dd className="m-0">
                    <StatusPill
                      tone={invoiceStatusBadge(selectedInvoice.status).tone}
                      label={invoiceStatusBadge(selectedInvoice.status).label}
                    />
                  </dd>
                </div>
                {selectedInvoice.provider_ref && (
                  <div className="flex justify-between gap-4">
                    <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Provider reference</dt>
                    <dd className="m-0 font-mono text-xs">{selectedInvoice.provider_ref}</dd>
                  </div>
                )}
              </dl>
              <div className="flex justify-end pt-2">
                <DialogClose data-testid="billing-invoice-close">Close</DialogClose>
              </div>
            </div>
          )}
        </DialogContent>
      </DialogRoot>
    </section>
  );
}
