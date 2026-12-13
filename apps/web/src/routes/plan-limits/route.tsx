import { useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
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
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import {
  PLAN_ENTITLEMENTS_KEY,
  fetchEntitlements,
  fetchPlanAccount,
  planAccountKey,
  resolveNextUpgradePlan,
  startPlanUpgradeCheckout,
  usagePercent,
  type CheckoutSession,
} from './queries';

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
export function PlanLimitsRoute({ forcedState, onCheckoutOpen }: PlanLimitsRouteProps = {}) {
  const api = useApiClient();
  const auth = useAuth();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canReadEntitlements = hasPermission('entitlement', 'read');
  const canReadAccount = hasPermission('account', 'read');
  const canAdminBilling = hasPermission('billing', 'admin');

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
                    <StatusPill tone="ok" label={`Plan: ${entitlements.plan_name}`} />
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
