import { useEffect, useState, type FormEvent } from 'react';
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
  EntityLabel,
  Input,
  ScreenState,
  StatusPill,
  Switch,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import {
  PLAN_ENTITLEMENTS_KEY,
  fetchEntitlementUsageTrends,
  fetchEntitlements,
  fetchPlanAccount,
  planAccountKey,
  planUsageTrendsKey,
  resolveNextUpgradePlan,
  startPlanUpgradeCheckout,
  updateOrgLimits,
  usagePercent,
  type CheckoutSession,
} from './queries';
import { UsageTrendsCharts, type TrendWindowDays } from './UsageTrendsCharts';

export interface PlanLimitsRouteProps {
  /** Optional lifecycle override for deterministic unit tests. */
  forcedState?: ScreenLifecycleState;
  /** Optional checkout callback override for deterministic unit tests. */
  onCheckoutOpen?: (session: CheckoutSession) => void;
}

function meterStatus(used: number, limit: number): { tone: StatusTone; label: string } {
  const pct = usagePercent(used, limit);
  if (limit <= 0 || used >= limit) {
    return { tone: 'error', label: 'At limit' };
  }
  if (pct >= 80) {
    return { tone: 'warn', label: 'Near limit' };
  }
  return { tone: 'ok', label: 'Within limit' };
}

function QuotaMeterCard({
  testId,
  title,
  usedLabel,
  limitLabel,
  percent,
  tone,
  statusLabel,
  footnote,
}: {
  testId: string;
  title: string;
  usedLabel: string;
  limitLabel: string;
  percent: number;
  tone: StatusTone;
  statusLabel: string;
  footnote?: string;
}) {
  return (
    <Card data-testid={testId}>
      <CardHeader>
        <div className="flex items-center justify-between gap-2">
          <CardTitle>{title}</CardTitle>
          <StatusPill tone={tone} label={statusLabel} />
        </div>
        <CardDescription className="font-mono text-base font-semibold">
          {usedLabel} / {limitLabel}
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-2">
        <div
          className="h-2 w-full overflow-hidden"
          style={{
            backgroundColor: 'var(--hugo-fill-muted)',
            borderRadius: 'var(--hugo-radius-pill)',
          }}
        >
          <div
            className="h-full"
            style={{
              width: `${percent}%`,
              backgroundColor:
                tone === 'error'
                  ? 'var(--hugo-status-error)'
                  : tone === 'warn'
                    ? 'var(--hugo-status-warn)'
                    : 'var(--hugo-status-ok)',
            }}
          />
        </div>
        <div className="flex items-center justify-between text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
          <span>{percent}% used</span>
          {footnote && <span>{footnote}</span>}
        </div>
      </CardContent>
    </Card>
  );
}

/**
 * S24 — Plan and limits (`/portal/plan`, `WEB-PLAN-LIMITS`).
 *
 * Binds to `getEntitlements`, `getAccount`, and `createCheckout` via `@hugo/api-client-ts`.
 * Gates view by `entitlement:read` and upgrades (`plan-upgrade`) by `billing:admin`,
 * supports all 5 states, and displays visible text status labels on every quota meter.
 */
function formatMonthlyPriceBadge(cents: number | undefined, currency = 'usd'): string {
  if (!cents || cents <= 0) return 'Free ($0/mo)';
  const amount = (cents / 100).toLocaleString('en-US', {
    minimumFractionDigits: cents % 100 === 0 ? 0 : 2,
    maximumFractionDigits: 2,
  });
  const prefix = currency.toLowerCase() === 'usd' ? '$' : `${currency.toUpperCase()} `;
  return `${prefix}${amount}/mo`;
}

function formatCompactTokens(tokens: number | undefined): string {
  const n = tokens ?? 0;
  if (n <= 0) return 'Unlimited';
  if (n >= 1_000_000_000) return `${(n / 1_000_000_000).toFixed(1).replace(/\.0$/, '')}B`;
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1).replace(/\.0$/, '')}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1).replace(/\.0$/, '')}K`;
  return String(n);
}

export function PlanLimitsRoute({ forcedState, onCheckoutOpen }: PlanLimitsRouteProps = {}) {
  const api = useApiClient();
  const auth = useAuth();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canReadEntitlements = hasPermission('entitlement', 'read');
  const canReadAccount = hasPermission('account', 'read');
  const canAdminBilling = hasPermission('billing', 'admin');

  const [trendDays, setTrendDays] = useState<TrendWindowDays>(14);
  const [editingLimits, setEditingLimits] = useState(false);

  // Per-Member Limits inline draft state
  const [pmEnabled, setPmEnabled] = useState(false);
  const [pmTokens, setPmTokens] = useState('0');
  const [pmBots, setPmBots] = useState('0');
  const [pmCompanions, setPmCompanions] = useState('0');
  const [pmRuns, setPmRuns] = useState('0');
  const [pmSpendUsd, setPmSpendUsd] = useState('0.00');

  // Aggregate Team Limits inline draft state
  const [tlEnabled, setTlEnabled] = useState(false);
  const [tlTokens, setTlTokens] = useState('0');
  const [tlSeats, setTlSeats] = useState('0');
  const [tlBots, setTlBots] = useState('0');
  const [tlCompanions, setTlCompanions] = useState('0');
  const [tlConcurrentRuns, setTlConcurrentRuns] = useState('0');
  const [tlSpendUsd, setTlSpendUsd] = useState('0.00');

  const [checkoutSession, setCheckoutSession] = useState<CheckoutSession | null>(null);
  const [notice, setNotice] = useState<{
    tone: StatusTone;
    label: string;
    message: string;
  } | null>(null);

  const queriesEnabled =
    forcedState === undefined && permissionsLoaded && canReadEntitlements && online;

  const entitlementsQuery = useQuery({
    queryKey: PLAN_ENTITLEMENTS_KEY,
    enabled: queriesEnabled,
    queryFn: ({ signal }) => fetchEntitlements(api, signal),
  });

  const trendsQuery = useQuery({
    queryKey: planUsageTrendsKey(trendDays),
    enabled: queriesEnabled,
    queryFn: ({ signal }) => fetchEntitlementUsageTrends(api, trendDays, signal),
  });

  useEffect(() => {
    const ent = entitlementsQuery.data;
    if (!ent || editingLimits) return;
    const pm = ent.per_member_limits;
    setPmEnabled(Boolean(pm?.enabled));
    setPmTokens(String(pm?.monthly_tokens_limit ?? 0));
    setPmBots(String(pm?.max_bots_per_member ?? 0));
    setPmCompanions(String(pm?.max_companions_per_member ?? 0));
    setPmRuns(String(pm?.monthly_runs_limit ?? 0));
    setPmSpendUsd(((pm?.monthly_spend_cents_limit ?? 0) / 100).toFixed(2));

    const tl = ent.aggregate_team_limits;
    setTlEnabled(Boolean(tl?.enabled));
    setTlTokens(String(tl?.monthly_tokens_limit ?? 0));
    setTlSeats(String(tl?.max_seats ?? ent.limits.max_bots));
    setTlBots(String(tl?.max_bots ?? ent.limits.max_bots));
    setTlCompanions(String(tl?.max_companions ?? ent.limits.max_companions));
    setTlConcurrentRuns(String(tl?.max_concurrent_runs ?? 0));
    setTlSpendUsd(((tl?.monthly_spend_cents_limit ?? 0) / 100).toFixed(2));
  }, [entitlementsQuery.data, editingLimits]);

  const saveLimitsMutation = useMutation({
    mutationFn: async () => {
      const parseIntNonNeg = (v: string, label: string): number => {
        const n = Number.parseInt(v.trim(), 10);
        if (!Number.isFinite(n) || n < 0) throw new Error(`${label} must be >= 0.`);
        return n;
      };
      const parseUsdCents = (v: string, label: string): number => {
        const n = Number(v.trim());
        if (!Number.isFinite(n) || n < 0) throw new Error(`${label} must be >= 0.`);
        return Math.round(n * 100);
      };
      return updateOrgLimits(api, {
        reason: 'Updated organization per-member and aggregate team limits from Plan & Limits',
        per_member_limits: {
          enabled: pmEnabled,
          monthly_tokens_limit: parseIntNonNeg(pmTokens, 'Per-member monthly tokens'),
          max_bots_per_member: parseIntNonNeg(pmBots, 'Per-member max bots'),
          max_companions_per_member: parseIntNonNeg(pmCompanions, 'Per-member max companions'),
          monthly_runs_limit: parseIntNonNeg(pmRuns, 'Per-member monthly runs'),
          monthly_spend_cents_limit: parseUsdCents(pmSpendUsd, 'Per-member spend cap'),
        },
        aggregate_team_limits: {
          enabled: tlEnabled,
          monthly_tokens_limit: parseIntNonNeg(tlTokens, 'Team monthly tokens'),
          max_seats: parseIntNonNeg(tlSeats, 'Team max seats'),
          max_bots: parseIntNonNeg(tlBots, 'Team max bots'),
          max_companions: parseIntNonNeg(tlCompanions, 'Team max companions'),
          max_concurrent_runs: parseIntNonNeg(tlConcurrentRuns, 'Team concurrent runs'),
          monthly_spend_cents_limit: parseUsdCents(tlSpendUsd, 'Team monthly spend cap'),
        },
      });
    },
    onSuccess: (updated) => {
      setEditingLimits(false);
      queryClient.setQueryData(PLAN_ENTITLEMENTS_KEY, updated);
      void queryClient.invalidateQueries({ queryKey: PLAN_ENTITLEMENTS_KEY });
      void queryClient.invalidateQueries({ queryKey: ['plan', 'usage-trends'] });
      setNotice({
        tone: 'ok',
        label: 'Limits saved',
        message: 'Updated Per-Member Limits and Aggregate Team Limits for this organization.',
      });
    },
    onError: (err) => {
      setNotice({
        tone: 'error',
        label: 'Limits update failed',
        message: err instanceof Error ? err.message : 'Unable to save organization limits.',
      });
    },
  });

  const handleSaveLimits = (event: FormEvent) => {
    event.preventDefault();
    saveLimitsMutation.mutate();
  };

  const resolvedAccountId = entitlementsQuery.data?.account_id ?? auth.user?.accountId ?? '';
  const accountQueryEnabled = queriesEnabled && canReadAccount && resolvedAccountId !== '';
  const accountQuery = useQuery({
    queryKey: planAccountKey(resolvedAccountId),
    enabled: accountQueryEnabled,
    queryFn: ({ signal }) => fetchPlanAccount(api, resolvedAccountId, signal),
  });

  const currentPlanId = entitlementsQuery.data?.plan_id ?? null;
  const nextUpgradePlan = currentPlanId ? resolveNextUpgradePlan(currentPlanId) : null;
  const canUpgradePlan =
    !entitlementsQuery.isPending &&
    !entitlementsQuery.isError &&
    currentPlanId !== null &&
    nextUpgradePlan !== null;

  const upgradeMutation = useMutation({
    mutationFn: async () => {
      if (!currentPlanId || !nextUpgradePlan) {
        throw new Error('This account is already on the highest available plan.');
      }
      return startPlanUpgradeCheckout(api, {
        currentPlanId,
        targetPlanId: nextUpgradePlan,
      });
    },
    onSuccess: (session) => {
      setCheckoutSession(session);
      onCheckoutOpen?.(session);
      setNotice({
        tone: 'ok',
        label: 'Checkout open',
        message: `Upgrade checkout session ${session.id} ready.`,
      });
    },
    onError: (err) => {
      setNotice({
        tone: 'error',
        label: 'Upgrade failed',
        message: err instanceof Error ? err.message : 'Unable to start upgrade checkout.',
      });
    },
  });

  const handleRetry = () => {
    void Promise.all([
      entitlementsQuery.refetch(),
      canReadAccount && resolvedAccountId ? accountQuery.refetch() : Promise.resolve(),
    ]);
  };

  if (forcedState === undefined && permissionsLoaded && !canReadEntitlements) {
    return (
      <section data-testid="screen-portal-plan" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view plan and entitlement limits (missing entitlement:read)."
          />
        </div>
      </section>
    );
  }

  const entitlements = entitlementsQuery.data;

  const resolvedState: ScreenLifecycleState = (() => {
    if (forcedState !== undefined) return forcedState;
    if (!online) return 'offline';
    if (!permissionsLoaded || entitlementsQuery.isPending) return 'loading';
    if (entitlementsQuery.isError) return 'error';
    if (!entitlements) return 'empty';
    return 'ready';
  })();

  const headerPill: { tone: StatusTone; label: string } = (() => {
    switch (resolvedState) {
      case 'loading':
        return { tone: 'info', label: 'Loading' };
      case 'offline':
        return { tone: 'warn', label: 'Offline' };
      case 'error':
        return { tone: 'error', label: 'Error' };
      case 'empty':
        return { tone: 'idle', label: 'No plan assigned' };
      case 'ready':
        return { tone: 'ok', label: entitlements?.plan_name ?? 'Active plan' };
      default: {
        const _exhaustive: never = resolvedState;
        return _exhaustive;
      }
    }
  })();

  return (
    <section data-testid="screen-portal-plan" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Plan and limits</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Inspect resolved account entitlements, active operator overrides, member allocations, and live quota usage.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            tone={headerPill.tone}
            label={headerPill.label}
            data-testid="plan-status-pill"
          />
          <PermissionGate require={{ obj: 'billing', act: 'admin' }}>
            <Button
              type="button"
              data-testid="plan-upgrade"
              disabled={
                !online || !canAdminBilling || !canUpgradePlan || upgradeMutation.isPending
              }
              onClick={() => upgradeMutation.mutate()}
            >
              {upgradeMutation.isPending
                ? 'Opening checkout…'
                : currentPlanId !== null && nextUpgradePlan === null
                  ? 'Top plan active'
                  : 'Upgrade plan'}
            </Button>
          </PermissionGate>
        </div>
      </header>

      {notice && (
        <Card data-testid="plan-notice" role="status">
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <StatusPill tone={notice.tone} label={notice.label} />
            <span>{notice.message}</span>
          </div>
        </Card>
      )}

      {checkoutSession && (
        <Card data-testid="plan-checkout-banner" role="status">
          <div className="flex flex-wrap items-center justify-between gap-3 text-sm">
            <div className="flex flex-wrap items-center gap-2">
              <StatusPill tone="info" label="Checkout ready" />
              <span>
                Upgrade session <code className="font-mono text-xs">{checkoutSession.id}</code> created.
              </span>
            </div>
            <a
              href={checkoutSession.url}
              target="_blank"
              rel="noreferrer"
              data-testid="plan-checkout-link"
              className="underline"
              style={{ color: 'var(--hugo-ink-accent)' }}
            >
              Continue to checkout
            </a>
          </div>
        </Card>
      )}

      <ScreenState
        state={resolvedState}
        emptyTitle="No plan entitlements found"
        emptyDescription="Entitlement metadata has not been provisioned for this account yet."
        errorMessage={
          entitlementsQuery.error instanceof Error
            ? entitlementsQuery.error.message
            : 'Unable to load plan entitlements.'
        }
        onRetry={handleRetry}
        retryTestId="plan-retry"
      >
        {resolvedState === 'offline' ? (
          <div className="pt-2">
            <Button type="button" size="sm" data-testid="plan-retry" onClick={handleRetry}>
              Retry connection
            </Button>
          </div>
        ) : (
          entitlements && (
            <div className="space-y-4">
              <Card data-testid="plan-summary-card">
                <CardHeader>
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <CardTitle>
                        <EntityLabel
                          id={entitlements.account_id}
                          displayName={accountQuery.data?.name ?? accountQuery.data?.slug}
                        />{' '}
                        ·{' '}
                        <EntityLabel
                          id={entitlements.plan_id}
                          displayName={entitlements.plan_name}
                        />
                      </CardTitle>
                      <CardDescription>
                        Plan:{' '}
                        <EntityLabel
                          id={entitlements.plan_id}
                          displayName={entitlements.plan_name}
                        />{' '}
                        · Account:{' '}
                        <EntityLabel
                          id={entitlements.account_id}
                          displayName={accountQuery.data?.slug ?? accountQuery.data?.name}
                        />
                      </CardDescription>
                    </div>
                    <div className="flex flex-wrap items-center gap-2">
                      <StatusPill
                        tone="info"
                        data-testid="plan-monthly-price-pill"
                        label={formatMonthlyPriceBadge(
                          entitlements.price_monthly_cents,
                          entitlements.currency,
                        )}
                      />
                      <StatusPill tone="ok" label={`Plan: ${entitlements.plan_name}`} />
                    </div>
                  </div>
                </CardHeader>
                <CardContent>
                  <div className="flex flex-wrap gap-4 text-xs">
                    <div>
                      <span style={{ color: 'var(--hugo-ink-secondary)' }}>Allowed computer sizes: </span>
                      <span className="font-mono font-medium" data-testid="plan-allowed-sizes">
                        {entitlements.limits.allowed_sizes.join(', ') || 'none'}
                      </span>
                    </div>
                    <div>
                      <span style={{ color: 'var(--hugo-ink-secondary)' }}>Allowed providers: </span>
                      <span className="font-mono font-medium" data-testid="plan-allowed-providers">
                        {entitlements.limits.allowed_providers.join(', ') || 'none'}
                      </span>
                    </div>
                  </div>
                </CardContent>
              </Card>

              {/* CR-035 Configurable Per-Member & Aggregate Team Limits */}
              <div className="space-y-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <h2 className="m-0 text-base font-semibold">
                      Per-Member &amp; Aggregate Team Limits
                    </h2>
                    <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Both limit scopes can be enabled or disabled independently.
                    </p>
                  </div>
                  <PermissionGate require={{ obj: 'billing', act: 'admin' }}>
                    <Button
                      type="button"
                      size="sm"
                      variant={editingLimits ? 'outline' : 'default'}
                      data-testid="plan-limits-edit-toggle"
                      style={{ paddingInline: '14px' }}
                      disabled={!online || saveLimitsMutation.isPending}
                      onClick={() => setEditingLimits((v) => !v)}
                    >
                      {editingLimits ? 'Cancel edit' : 'Configure limits'}
                    </Button>
                  </PermissionGate>
                </div>

                {editingLimits ? (
                  <Card data-testid="plan-limits-editor-card">
                    <CardContent className="pt-4">
                      <form onSubmit={handleSaveLimits} className="space-y-4">
                        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
                          <div
                            className="space-y-3 rounded-lg border p-4"
                            style={{ borderColor: 'var(--hugo-fill-border)' }}
                          >
                            <div className="flex items-center justify-between gap-2">
                              <strong className="text-sm">Per-Member Limits</strong>
                              <Switch
                                data-testid="plan-per-member-enabled-toggle"
                                label={pmEnabled ? 'Enabled' : 'Disabled'}
                                checked={pmEnabled}
                                onCheckedChange={setPmEnabled}
                              />
                            </div>
                            <div className="grid grid-cols-2 gap-2.5 text-xs">
                              <label className="flex flex-col gap-1">
                                <span>Monthly Tokens</span>
                                <Input
                                  data-testid="plan-per-member-tokens-input"
                                  disabled={!pmEnabled}
                                  value={pmTokens}
                                  onChange={(e) => setPmTokens(e.target.value)}
                                />
                              </label>
                              <label className="flex flex-col gap-1">
                                <span>Max Bots / Member</span>
                                <Input
                                  data-testid="plan-per-member-bots-input"
                                  disabled={!pmEnabled}
                                  value={pmBots}
                                  onChange={(e) => setPmBots(e.target.value)}
                                />
                              </label>
                              <label className="flex flex-col gap-1">
                                <span>Max Companions</span>
                                <Input
                                  data-testid="plan-per-member-companions-input"
                                  disabled={!pmEnabled}
                                  value={pmCompanions}
                                  onChange={(e) => setPmCompanions(e.target.value)}
                                />
                              </label>
                              <label className="flex flex-col gap-1">
                                <span>Monthly Runs</span>
                                <Input
                                  data-testid="plan-per-member-runs-input"
                                  disabled={!pmEnabled}
                                  value={pmRuns}
                                  onChange={(e) => setPmRuns(e.target.value)}
                                />
                              </label>
                              <label className="col-span-2 flex flex-col gap-1">
                                <span>Monthly Spend Cap (USD)</span>
                                <Input
                                  data-testid="plan-per-member-spend-input"
                                  disabled={!pmEnabled}
                                  value={pmSpendUsd}
                                  onChange={(e) => setPmSpendUsd(e.target.value)}
                                />
                              </label>
                            </div>
                          </div>

                          <div
                            className="space-y-3 rounded-lg border p-4"
                            style={{ borderColor: 'var(--hugo-fill-border)' }}
                          >
                            <div className="flex items-center justify-between gap-2">
                              <strong className="text-sm">Aggregate Team Limits</strong>
                              <Switch
                                data-testid="plan-team-limits-enabled-toggle"
                                label={tlEnabled ? 'Enabled' : 'Disabled'}
                                checked={tlEnabled}
                                onCheckedChange={setTlEnabled}
                              />
                            </div>
                            <div className="grid grid-cols-2 gap-2.5 text-xs">
                              <label className="flex flex-col gap-1">
                                <span>Team Monthly Tokens</span>
                                <Input
                                  data-testid="plan-team-tokens-input"
                                  disabled={!tlEnabled}
                                  value={tlTokens}
                                  onChange={(e) => setTlTokens(e.target.value)}
                                />
                              </label>
                              <label className="flex flex-col gap-1">
                                <span>Max Seats</span>
                                <Input
                                  data-testid="plan-team-seats-input"
                                  disabled={!tlEnabled}
                                  value={tlSeats}
                                  onChange={(e) => setTlSeats(e.target.value)}
                                />
                              </label>
                              <label className="flex flex-col gap-1">
                                <span>Max Bots</span>
                                <Input
                                  data-testid="plan-team-bots-input"
                                  disabled={!tlEnabled}
                                  value={tlBots}
                                  onChange={(e) => setTlBots(e.target.value)}
                                />
                              </label>
                              <label className="flex flex-col gap-1">
                                <span>Max Companions</span>
                                <Input
                                  data-testid="plan-team-companions-input"
                                  disabled={!tlEnabled}
                                  value={tlCompanions}
                                  onChange={(e) => setTlCompanions(e.target.value)}
                                />
                              </label>
                              <label className="flex flex-col gap-1">
                                <span>Max Concurrent Runs</span>
                                <Input
                                  data-testid="plan-team-concurrent-runs-input"
                                  disabled={!tlEnabled}
                                  value={tlConcurrentRuns}
                                  onChange={(e) => setTlConcurrentRuns(e.target.value)}
                                />
                              </label>
                              <label className="flex flex-col gap-1">
                                <span>Team Spend Cap (USD)</span>
                                <Input
                                  data-testid="plan-team-spend-input"
                                  disabled={!tlEnabled}
                                  value={tlSpendUsd}
                                  onChange={(e) => setTlSpendUsd(e.target.value)}
                                />
                              </label>
                            </div>
                          </div>
                        </div>

                        <div className="flex justify-end gap-2">
                          <Button
                            type="button"
                            variant="outline"
                            size="sm"
                            style={{ paddingInline: '14px' }}
                            disabled={saveLimitsMutation.isPending}
                            onClick={() => setEditingLimits(false)}
                          >
                            Cancel
                          </Button>
                          <Button
                            type="submit"
                            variant="primary"
                            size="sm"
                            data-testid="plan-limits-save"
                            style={{ paddingInline: '16px' }}
                            disabled={!online || !canAdminBilling || saveLimitsMutation.isPending}
                          >
                            {saveLimitsMutation.isPending ? 'Saving…' : 'Save limits'}
                          </Button>
                        </div>
                      </form>
                    </CardContent>
                  </Card>
                ) : (
                  <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
                    <Card data-testid="plan-per-member-limits-card">
                      <CardHeader>
                        <div className="flex items-center justify-between gap-2">
                          <CardTitle>Per-Member Limits</CardTitle>
                          <StatusPill
                            tone={entitlements.per_member_limits?.enabled ? 'ok' : 'idle'}
                            label={entitlements.per_member_limits?.enabled ? 'Enabled' : 'Disabled'}
                          />
                        </div>
                        <CardDescription>
                          Caps enforced individually per organization member each month.
                        </CardDescription>
                      </CardHeader>
                      <CardContent className="grid grid-cols-2 gap-2 text-xs">
                        <div>
                          <span style={{ color: 'var(--hugo-ink-muted)' }}>Monthly tokens: </span>
                          <strong className="font-mono">
                            {formatCompactTokens(entitlements.per_member_limits?.monthly_tokens_limit)}
                          </strong>
                        </div>
                        <div>
                          <span style={{ color: 'var(--hugo-ink-muted)' }}>Max bots: </span>
                          <strong className="font-mono">
                            {entitlements.per_member_limits?.max_bots_per_member || 'Unlimited'}
                          </strong>
                        </div>
                        <div>
                          <span style={{ color: 'var(--hugo-ink-muted)' }}>Max companions: </span>
                          <strong className="font-mono">
                            {entitlements.per_member_limits?.max_companions_per_member || 'Unlimited'}
                          </strong>
                        </div>
                        <div>
                          <span style={{ color: 'var(--hugo-ink-muted)' }}>Monthly runs: </span>
                          <strong className="font-mono">
                            {entitlements.per_member_limits?.monthly_runs_limit || 'Unlimited'}
                          </strong>
                        </div>
                        <div className="col-span-2">
                          <span style={{ color: 'var(--hugo-ink-muted)' }}>Spend cap / member: </span>
                          <strong className="font-mono">
                            {entitlements.per_member_limits?.monthly_spend_cents_limit
                              ? `$${(entitlements.per_member_limits.monthly_spend_cents_limit / 100).toFixed(2)}/mo`
                              : 'Unlimited'}
                          </strong>
                        </div>
                      </CardContent>
                    </Card>

                    <Card data-testid="plan-aggregate-team-limits-card">
                      <CardHeader>
                        <div className="flex items-center justify-between gap-2">
                          <CardTitle>Aggregate Team Limits</CardTitle>
                          <StatusPill
                            tone={entitlements.aggregate_team_limits?.enabled ? 'ok' : 'idle'}
                            label={
                              entitlements.aggregate_team_limits?.enabled ? 'Enabled' : 'Disabled'
                            }
                          />
                        </div>
                        <CardDescription>
                          Organization-wide pooled ceilings across all members and bots.
                        </CardDescription>
                      </CardHeader>
                      <CardContent className="grid grid-cols-2 gap-2 text-xs">
                        <div>
                          <span style={{ color: 'var(--hugo-ink-muted)' }}>Team tokens: </span>
                          <strong className="font-mono">
                            {formatCompactTokens(
                              entitlements.aggregate_team_limits?.monthly_tokens_limit,
                            )}
                          </strong>
                        </div>
                        <div>
                          <span style={{ color: 'var(--hugo-ink-muted)' }}>Max seats: </span>
                          <strong className="font-mono">
                            {entitlements.aggregate_team_limits?.max_seats || 'Unlimited'}
                          </strong>
                        </div>
                        <div>
                          <span style={{ color: 'var(--hugo-ink-muted)' }}>Max bots: </span>
                          <strong className="font-mono">
                            {entitlements.aggregate_team_limits?.max_bots || 'Unlimited'}
                          </strong>
                        </div>
                        <div>
                          <span style={{ color: 'var(--hugo-ink-muted)' }}>Max companions: </span>
                          <strong className="font-mono">
                            {entitlements.aggregate_team_limits?.max_companions || 'Unlimited'}
                          </strong>
                        </div>
                        <div>
                          <span style={{ color: 'var(--hugo-ink-muted)' }}>Concurrent runs: </span>
                          <strong className="font-mono">
                            {entitlements.aggregate_team_limits?.max_concurrent_runs || 'Unlimited'}
                          </strong>
                        </div>
                        <div>
                          <span style={{ color: 'var(--hugo-ink-muted)' }}>Team spend cap: </span>
                          <strong className="font-mono">
                            {entitlements.aggregate_team_limits?.monthly_spend_cents_limit
                              ? `$${(entitlements.aggregate_team_limits.monthly_spend_cents_limit / 100).toFixed(2)}/mo`
                              : 'Unlimited'}
                          </strong>
                        </div>
                      </CardContent>
                    </Card>
                  </div>
                )}
              </div>

              {/* CR-035 Visual Usage & Cost Trend Charts */}
              <UsageTrendsCharts
                trends={trendsQuery.data}
                days={trendDays}
                onChangeDays={setTrendDays}
                loading={trendsQuery.isPending}
              />

              <div
                data-testid="plan-limits-grid"
                className="grid grid-cols-1 gap-4 md:grid-cols-2 lg:grid-cols-3"
              >
                <QuotaMeterCard
                  testId="quota-bots"
                  title="Active bots"
                  usedLabel={String(entitlements.usage.bots)}
                  limitLabel={String(entitlements.limits.max_bots)}
                  percent={usagePercent(entitlements.usage.bots, entitlements.limits.max_bots)}
                  tone={meterStatus(entitlements.usage.bots, entitlements.limits.max_bots).tone}
                  statusLabel={
                    meterStatus(entitlements.usage.bots, entitlements.limits.max_bots).label
                  }
                />

                <QuotaMeterCard
                  testId="quota-companions"
                  title="Companion computers"
                  usedLabel={String(entitlements.usage.companions)}
                  limitLabel={String(entitlements.limits.max_companions)}
                  percent={usagePercent(
                    entitlements.usage.companions,
                    entitlements.limits.max_companions,
                  )}
                  tone={
                    meterStatus(entitlements.usage.companions, entitlements.limits.max_companions)
                      .tone
                  }
                  statusLabel={
                    meterStatus(entitlements.usage.companions, entitlements.limits.max_companions)
                      .label
                  }
                  footnote={`${entitlements.usage.managed_companions} managed · ${entitlements.usage.own_provider_companions} own · ${entitlements.usage.local_docker_computers} local excluded`}
                />

                <QuotaMeterCard
                  testId="quota-always-on"
                  title="Always-on companions"
                  usedLabel={String(entitlements.usage.always_on)}
                  limitLabel={String(entitlements.limits.max_always_on)}
                  percent={usagePercent(
                    entitlements.usage.always_on,
                    entitlements.limits.max_always_on,
                  )}
                  tone={
                    meterStatus(entitlements.usage.always_on, entitlements.limits.max_always_on)
                      .tone
                  }
                  statusLabel={
                    meterStatus(entitlements.usage.always_on, entitlements.limits.max_always_on)
                      .label
                  }
                />

                <QuotaMeterCard
                  testId="quota-computer-hours"
                  title="Cloud computer hours / mo"
                  usedLabel={`${entitlements.usage.computer_hours_used.toFixed(1)}h`}
                  limitLabel={`${entitlements.limits.computer_hours_per_mo}h`}
                  percent={usagePercent(
                    entitlements.usage.computer_hours_used,
                    entitlements.limits.computer_hours_per_mo,
                  )}
                  tone={
                    meterStatus(
                      entitlements.usage.computer_hours_used,
                      entitlements.limits.computer_hours_per_mo,
                    ).tone
                  }
                  statusLabel={
                    meterStatus(
                      entitlements.usage.computer_hours_used,
                      entitlements.limits.computer_hours_per_mo,
                    ).label
                  }
                  footnote="Own-provider & local Docker consume 0h"
                />

                <QuotaMeterCard
                  testId="quota-routines"
                  title="Max routines per bot"
                  usedLabel={String(entitlements.usage.routines_max_per_bot)}
                  limitLabel={String(entitlements.limits.max_routines_per_bot)}
                  percent={usagePercent(
                    entitlements.usage.routines_max_per_bot,
                    entitlements.limits.max_routines_per_bot,
                  )}
                  tone={
                    meterStatus(
                      entitlements.usage.routines_max_per_bot,
                      entitlements.limits.max_routines_per_bot,
                    ).tone
                  }
                  statusLabel={
                    meterStatus(
                      entitlements.usage.routines_max_per_bot,
                      entitlements.limits.max_routines_per_bot,
                    ).label
                  }
                />

                <QuotaMeterCard
                  testId="quota-inference-credit"
                  title="Included HuGo inference credit"
                  usedLabel={`$${entitlements.usage.inference_credit_used_usd.toFixed(2)}`}
                  limitLabel={`$${entitlements.limits.inference_credit_usd.toFixed(2)}`}
                  percent={usagePercent(
                    entitlements.usage.inference_credit_used_usd,
                    entitlements.limits.inference_credit_usd,
                  )}
                  tone={
                    meterStatus(
                      entitlements.usage.inference_credit_used_usd,
                      entitlements.limits.inference_credit_usd,
                    ).tone
                  }
                  statusLabel={
                    meterStatus(
                      entitlements.usage.inference_credit_used_usd,
                      entitlements.limits.inference_credit_usd,
                    ).label
                  }
                />
              </div>

              {entitlements.overrides.length > 0 && (
                <Card>
                  <CardHeader>
                    <CardTitle>Active operator overrides</CardTitle>
                    <CardDescription>
                      Per-account entitlement overrides applied on top of {entitlements.plan_name} defaults.
                    </CardDescription>
                  </CardHeader>
                  <CardContent>
                    <table
                      data-testid="plan-overrides-table"
                      aria-label="Operator entitlement overrides"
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
                          <th className="px-2.5 py-2">Key</th>
                          <th className="px-2.5 py-2">Override Value</th>
                          <th className="px-2.5 py-2">Set By</th>
                          <th className="px-2.5 py-2">Reason</th>
                          <th className="px-2.5 py-2">Updated</th>
                        </tr>
                      </thead>
                      <tbody>
                        {entitlements.overrides.map((ov) => (
                          <tr
                            key={ov.key}
                            className="border-b"
                            style={{ borderColor: 'var(--hugo-fill-border)' }}
                          >
                            <td className="px-2.5 py-2 font-mono font-medium">{ov.key}</td>
                            <td className="px-2.5 py-2 font-mono">{JSON.stringify(ov.value)}</td>
                            <td className="px-2.5 py-2">
                              <EntityLabel
                                id={ov.set_by}
                                displayName={
                                  ov.set_by === auth.user?.id
                                    ? auth.user?.name || auth.user?.email
                                    : undefined
                                }
                              />
                            </td>
                            <td className="px-2.5 py-2">{ov.reason}</td>
                            <td className="px-2.5 py-2 font-mono">{ov.set_at}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </CardContent>
                </Card>
              )}

              {entitlements.member_allocations.length > 0 && (
                <Card>
                  <CardHeader>
                    <CardTitle>Organization per-member allocations</CardTitle>
                    <CardDescription>
                      Sub-allocation caps within this organization&apos;s pooled quota.
                    </CardDescription>
                  </CardHeader>
                  <CardContent>
                    <table
                      data-testid="plan-member-allocations-table"
                      aria-label="Organization member allocations"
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
                          <th className="px-2.5 py-2">Member</th>
                          <th className="px-2.5 py-2 text-right">Max Bots</th>
                          <th className="px-2.5 py-2 text-right">Max Companions</th>
                          <th className="px-2.5 py-2 text-right">Max Always-On</th>
                          <th className="px-2.5 py-2 text-right">Hours / Mo</th>
                        </tr>
                      </thead>
                      <tbody>
                        {entitlements.member_allocations.map((alloc) => (
                          <tr
                            key={alloc.user_id}
                            className="border-b"
                            style={{ borderColor: 'var(--hugo-fill-border)' }}
                          >
                            <td className="px-2.5 py-2">
                              {alloc.user_id === '*' ? (
                                'All members (default)'
                              ) : (
                                <EntityLabel
                                  id={alloc.user_id}
                                  displayName={
                                    alloc.user_id === auth.user?.id
                                      ? auth.user?.name || auth.user?.email
                                      : undefined
                                  }
                                  fallbackLabel="Workspace member"
                                />
                              )}
                            </td>
                            <td className="px-2.5 py-2 text-right font-mono">
                              {alloc.max_bots ?? '—'}
                            </td>
                            <td className="px-2.5 py-2 text-right font-mono">
                              {alloc.max_companions ?? '—'}
                            </td>
                            <td className="px-2.5 py-2 text-right font-mono">
                              {alloc.max_always_on ?? '—'}
                            </td>
                            <td className="px-2.5 py-2 text-right font-mono">
                              {alloc.computer_hours_per_mo ?? '—'}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </CardContent>
                </Card>
              )}
            </div>
          )
        )}
      </ScreenState>
    </section>
  );
}
