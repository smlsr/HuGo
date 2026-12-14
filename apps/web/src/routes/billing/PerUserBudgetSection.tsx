import { useEffect, useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useApiClient } from '../../app/api';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  EntityLabel,
  Input,
  StatusPill,
  Switch,
  type StatusTone,
} from '../../components/ui';
import {
  BILLING_PER_USER_BUDGET_KEY,
  fetchPerUserBudget,
  savePerUserBudget,
  type PerUserBudgetMemberStatus,
  type PerUserBudgetResponse,
} from './queries';

function formatCentsUsd(cents: number | undefined): string {
  return new Intl.NumberFormat('en-US', {
    style: 'currency',
    currency: 'USD',
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  }).format((cents ?? 0) / 100);
}

function memberStatusMeta(status: PerUserBudgetMemberStatus['status']): {
  tone: StatusTone;
  label: string;
} {
  switch (status) {
    case 'ok':
      return { tone: 'ok', label: 'OK' };
    case 'soft_alert_sent':
      return { tone: 'warn', label: 'Soft Alert Sent' };
    case 'hard_stopped':
      return { tone: 'error', label: 'Hard Stopped' };
    default: {
      const _exhaustive: never = status;
      return _exhaustive;
    }
  }
}

export interface PerUserBudgetSectionProps {
  enabled: boolean;
  onNotice?: (notice: { tone: StatusTone; label: string; message: string }) => void;
}

/**
 * Org-wide global Per-User Budget card (CR-035) embedded in S23 (`/portal/billing`).
 * Soft budget sends a once-per-period alert email; Hard budget enforces HTTP 402 stop.
 */
export function PerUserBudgetSection({ enabled, onNotice }: PerUserBudgetSectionProps) {
  const api = useApiClient();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();
  const { hasPermission } = usePermissions();
  const canAdminBilling = hasPermission('billing', 'admin');

  const [policyEnabled, setPolicyEnabled] = useState(false);
  const [softDollars, setSoftDollars] = useState('15.00');
  const [hardDollars, setHardDollars] = useState('50.00');
  const [version, setVersion] = useState(0);
  const [dirty, setDirty] = useState(false);
  const [hydratedKey, setHydratedKey] = useState<string | null>(null);
  const [formError, setFormError] = useState<string | null>(null);

  const query = useQuery({
    queryKey: BILLING_PER_USER_BUDGET_KEY,
    enabled,
    queryFn: ({ signal }) => fetchPerUserBudget(api, signal),
  });

  const data = query.data;

  useEffect(() => {
    if (!data || dirty) return;
    const key = `${data.account_id}:${data.config.version}:${String(data.config.enabled)}:${data.config.soft_budget_cents}:${data.config.hard_budget_cents}`;
    if (hydratedKey === key) return;
    setPolicyEnabled(data.config.enabled);
    setSoftDollars((data.config.soft_budget_cents / 100).toFixed(2));
    setHardDollars((data.config.hard_budget_cents / 100).toFixed(2));
    setVersion(data.config.version);
    setHydratedKey(key);
  }, [data, dirty, hydratedKey]);

  const saveMutation = useMutation({
    mutationFn: async (): Promise<PerUserBudgetResponse> => {
      const softTrim = softDollars.trim();
      const hardTrim = hardDollars.trim();
      if (softTrim === '') {
        throw new Error('Soft alert budget is required (enter 0 to disable soft alerts).');
      }
      if (hardTrim === '') {
        throw new Error('Hard stop budget is required (enter 0 to disable hard stops).');
      }
      const softVal = Number(softTrim);
      const hardVal = Number(hardTrim);
      if (!Number.isFinite(softVal) || softVal < 0) {
        throw new Error('Soft alert budget must be a non-negative USD amount.');
      }
      if (!Number.isFinite(hardVal) || hardVal < 0) {
        throw new Error('Hard stop budget must be a non-negative USD amount.');
      }
      const softCents = Math.round(softVal * 100);
      const hardCents = Math.round(hardVal * 100);
      if (hardCents > 0 && softCents > hardCents) {
        throw new Error('Hard stop budget must be greater than or equal to soft alert budget.');
      }
      return savePerUserBudget(api, {
        enabled: policyEnabled,
        soft_budget_cents: softCents,
        hard_budget_cents: hardCents,
        base_version: version,
      });
    },
    onSuccess: (updated) => {
      setFormError(null);
      setDirty(false);
      setPolicyEnabled(updated.config.enabled);
      setSoftDollars((updated.config.soft_budget_cents / 100).toFixed(2));
      setHardDollars((updated.config.hard_budget_cents / 100).toFixed(2));
      setVersion(updated.config.version);
      queryClient.setQueryData(BILLING_PER_USER_BUDGET_KEY, updated);
      onNotice?.({
        tone: 'ok',
        label: 'Per-user budget saved',
        message: updated.config.enabled
          ? `Per-member budget enabled (Soft alert ${formatCentsUsd(updated.config.soft_budget_cents)} · Hard stop ${formatCentsUsd(updated.config.hard_budget_cents)}).`
          : 'Org-wide per-user budget disabled.',
      });
    },
    onError: (err) => {
      const msg = err instanceof Error ? err.message : 'Unable to save per-user budget.';
      setFormError(msg);
      if (msg.toLowerCase().includes('updated by another admin') || msg.toLowerCase().includes('conflict')) {
        void query.refetch().then((res) => {
          if (res.data) {
            setVersion(res.data.config.version);
          }
        });
      }
      onNotice?.({
        tone: 'error',
        label: 'Per-user budget failed',
        message: msg,
      });
    },
  });

  if (query.isError) {
    return (
      <Card data-testid="per-user-budget-card">
        <CardHeader>
          <CardTitle>Organization Per-User Monthly Budget</CardTitle>
          <CardDescription>
            Unable to load organization per-user budget settings.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
            <span style={{ color: 'var(--hugo-status-danger)' }}>
              {query.error instanceof Error ? query.error.message : 'Failed to load per-user budget.'}
            </span>
            <Button
              type="button"
              variant="outline"
              size="sm"
              data-testid="per-user-budget-retry"
              onClick={() => void query.refetch()}
            >
              Retry
            </Button>
          </div>
        </CardContent>
      </Card>
    );
  }

  if (query.isSuccess && data === null) {
    return null;
  }

  const handleSubmit = (event: FormEvent) => {
    event.preventDefault();
    setFormError(null);
    saveMutation.mutate();
  };

  const members = data?.members ?? [];

  return (
    <Card data-testid="per-user-budget-card">
      <CardHeader>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <CardTitle>Organization Per-User Monthly Budget</CardTitle>
            <CardDescription>
              Global monthly spend guardrails applied per member ({data?.period ?? 'current UTC month'}). Soft budget triggers one alert email per billing period; Hard budget stops HuGo Cloud usage for that member.
            </CardDescription>
          </div>
          <StatusPill
            data-testid="per-user-budget-status-pill"
            tone={query.isPending ? 'info' : policyEnabled ? 'ok' : 'idle'}
            label={query.isPending ? 'Loading' : policyEnabled ? 'Enabled' : 'Disabled'}
          />
        </div>
      </CardHeader>
      <CardContent className="space-y-4">
        {formError && (
          <div
            role="alert"
            data-testid="per-user-budget-error"
            className="flex items-center gap-2 rounded-md border px-3 py-2 text-xs"
            style={{
              borderColor: 'var(--hugo-status-error)',
              backgroundColor: 'var(--hugo-status-error-surface)',
              color: 'var(--hugo-status-error)',
            }}
          >
            <StatusPill tone="error" label="Validation error" />
            <span>{formError}</span>
          </div>
        )}

        <PermissionGate
          require={{ obj: 'billing', act: 'admin' }}
          fallback={
            <p
              className="m-0 text-xs"
              data-testid="per-user-budget-readonly"
              style={{ color: 'var(--hugo-ink-secondary)' }}
            >
              {data
                ? data.config.enabled
                  ? `Active policy: Soft alert at ${formatCentsUsd(data.config.soft_budget_cents)}/mo · Hard stop at ${formatCentsUsd(data.config.hard_budget_cents)}/mo (editing requires billing:admin).`
                  : 'Per-user budget policy is currently disabled (editing requires billing:admin).'
                : 'Loading per-user budget policy…'}
            </p>
          }
        >
          <form onSubmit={handleSubmit} noValidate className="space-y-3">
            <Switch
              data-testid="per-user-budget-enabled"
              label="Enable Org-wide per-user monthly budget policy"
              disabled={!online || query.isPending || saveMutation.isPending}
              checked={policyEnabled}
              onCheckedChange={(checked) => {
                setPolicyEnabled(checked);
                setDirty(true);
              }}
            />

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <label className="flex flex-col gap-1 text-xs font-medium">
                <span>Soft Budget — Email Alert (USD/mo)</span>
                <Input
                  type="number"
                  min={0}
                  step="0.01"
                  data-testid="per-user-budget-soft-input"
                  disabled={!online || query.isPending || saveMutation.isPending}
                  value={softDollars}
                  onChange={(e) => {
                    setSoftDollars(e.target.value);
                    setDirty(true);
                  }}
                />
              </label>

              <label className="flex flex-col gap-1 text-xs font-medium">
                <span>Hard Budget — Stop Usage (USD/mo)</span>
                <Input
                  type="number"
                  min={0}
                  step="0.01"
                  data-testid="per-user-budget-hard-input"
                  disabled={!online || query.isPending || saveMutation.isPending}
                  value={hardDollars}
                  onChange={(e) => {
                    setHardDollars(e.target.value);
                    setDirty(true);
                  }}
                />
              </label>

              <div className="flex items-end">
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="per-user-budget-save"
                  style={{ paddingInline: '16px' }}
                  disabled={!online || !canAdminBilling || query.isPending || saveMutation.isPending}
                >
                  {saveMutation.isPending ? 'Saving…' : 'Save per-user budget'}
                </Button>
              </div>
            </div>
          </form>
        </PermissionGate>

        {/* Per-Member Current Month Spend Breakdown */}
        {members.length > 0 && (
          <div className="space-y-2 border-t pt-3" style={{ borderColor: 'var(--hugo-fill-border)' }}>
            <h3 className="m-0 text-sm font-semibold">Member Spend &amp; Guardrail Status</h3>
            <div className="overflow-x-auto">
              <table
                data-testid="per-user-budget-members-table"
                aria-label="Organization members per-user budget status"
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
                    <th className="px-2.5 py-2">Role</th>
                    <th className="px-2.5 py-2 text-right">MTD Spend</th>
                    <th className="px-2.5 py-2 text-right">Soft %</th>
                    <th className="px-2.5 py-2 text-right">Hard %</th>
                    <th className="px-2.5 py-2">Status</th>
                  </tr>
                </thead>
                <tbody>
                  {members.map((m) => {
                    const st = memberStatusMeta(m.status);
                    return (
                      <tr
                        key={m.user_id}
                        data-testid={`per-user-budget-member-${m.user_id}`}
                        className="border-b"
                        style={{ borderColor: 'var(--hugo-fill-border)' }}
                      >
                        <td className="px-2.5 py-2">
                          <div className="font-medium">
                            <EntityLabel
                              id={m.user_id}
                              displayName={m.display_name || m.email}
                              fallbackLabel="Member"
                            />
                          </div>
                          {m.email && (
                            <div className="text-[11px]" style={{ color: 'var(--hugo-ink-muted)' }}>
                              {m.email}
                            </div>
                          )}
                        </td>
                        <td className="px-2.5 py-2 capitalize">{m.role}</td>
                        <td className="px-2.5 py-2 text-right font-mono font-semibold">
                          {formatCentsUsd(m.spend_cents)}
                        </td>
                        <td className="px-2.5 py-2 text-right font-mono">{m.soft_pct}%</td>
                        <td className="px-2.5 py-2 text-right font-mono">{m.hard_pct}%</td>
                        <td className="px-2.5 py-2">
                          <StatusPill tone={st.tone} label={st.label} />
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
