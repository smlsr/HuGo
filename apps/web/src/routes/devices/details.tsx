import { useMemo, useState } from 'react';
import { Link } from '@tanstack/react-router';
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
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  useDeviceDetailsQuery,
  useRevokeDeviceMutation,
  type Device,
  type DeviceDailyMetricPoint,
  type DeviceHistoryEvent,
} from './queries';

export interface DeviceDetailsRouteProps {
  deviceId: string;
}

const RANGE_OPTIONS = [7, 14, 30] as const;
type RangeDays = (typeof RANGE_OPTIONS)[number];

function formatCentsUsd(cents: number | undefined): string {
  const dollars = (cents ?? 0) / 100;
  return new Intl.NumberFormat('en-US', {
    style: 'currency',
    currency: 'USD',
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  }).format(dollars);
}

function formatNumber(n: number | undefined): string {
  return new Intl.NumberFormat('en-US').format(n ?? 0);
}

function deviceStatusMeta(device: Device): { tone: StatusTone; label: string; revoked: boolean } {
  if (device.revoked_at) {
    return { tone: 'error', label: 'Revoked', revoked: true };
  }
  if (device.reauth_required) {
    return { tone: 'warn', label: 'Re-auth required', revoked: false };
  }
  return { tone: 'ok', label: 'Online', revoked: false };
}

function taskStatusTone(status: string): { tone: StatusTone; label: string } {
  switch (status.toLowerCase()) {
    case 'running':
    case 'active':
    case 'queued':
      return { tone: 'info', label: status };
    case 'completed':
    case 'succeeded':
    case 'ok':
      return { tone: 'ok', label: status };
    case 'failed':
    case 'error':
      return { tone: 'error', label: status };
    case 'cancelled':
    case 'canceled':
    case 'paused':
      return { tone: 'warn', label: status };
    default:
      return { tone: 'idle', label: status || 'unknown' };
  }
}

function historyKindMeta(kind: DeviceHistoryEvent['kind']): { tone: StatusTone; label: string } {
  switch (kind) {
    case 'task_run':
      return { tone: 'info', label: 'Task Run' };
    case 'heartbeat':
      return { tone: 'ok', label: 'Heartbeat' };
    case 'lifecycle':
      return { tone: 'warn', label: 'Lifecycle' };
    case 'budget':
      return { tone: 'error', label: 'Budget' };
    default: {
      const _exhaustive: never = kind;
      return _exhaustive;
    }
  }
}

function DeviceDailyActivityChart({ series }: { series: readonly DeviceDailyMetricPoint[] }) {
  const chart = useMemo(() => {
    const width = 640;
    const height = 190;
    const padLeft = 44;
    const padRight = 18;
    const padTop = 18;
    const padBottom = 30;
    const innerW = width - padLeft - padRight;
    const innerH = height - padTop - padBottom;

    const maxCost = Math.max(1, ...series.map((p) => p.cost_cents));
    const maxTokens = Math.max(1, ...series.map((p) => p.tokens));
    const count = Math.max(1, series.length);
    const barSlot = innerW / count;
    const barW = Math.max(4, Math.min(24, barSlot * 0.56));

    const points = series.map((pt, idx) => {
      const xCenter = padLeft + idx * barSlot + barSlot / 2;
      const barH = Math.max(pt.cost_cents > 0 ? 4 : 0, (pt.cost_cents / maxCost) * innerH);
      const barY = padTop + innerH - barH;
      const tokenY = padTop + innerH - (pt.tokens / maxTokens) * innerH;
      return {
        pt,
        xCenter,
        barX: xCenter - barW / 2,
        barY,
        barH,
        barW,
        tokenY,
      };
    });

    const tokenPath = points
      .map((p, idx) => `${idx === 0 ? 'M' : 'L'} ${p.xCenter.toFixed(1)} ${p.tokenY.toFixed(1)}`)
      .join(' ');

    return {
      width,
      height,
      padLeft,
      padRight,
      padTop,
      padBottom,
      innerH,
      maxCost,
      maxTokens,
      points,
      tokenPath,
    };
  }, [series]);

  if (series.length === 0) {
    return (
      <p className="m-0 py-6 text-center text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
        No daily usage metrics recorded for this window yet.
      </p>
    );
  }

  const labelStep = Math.max(1, Math.ceil(series.length / 6));

  return (
    <div className="space-y-2" data-testid="device-details-chart">
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
        <div className="flex items-center gap-4" style={{ color: 'var(--hugo-ink-secondary)' }}>
          <span className="inline-flex items-center gap-1.5">
            <span
              aria-hidden="true"
              className="inline-block h-2.5 w-2.5 rounded-sm"
              style={{ backgroundColor: 'var(--hugo-identity-indigo)' }}
            />
            Daily Cost (max {formatCentsUsd(chart.maxCost)})
          </span>
          <span className="inline-flex items-center gap-1.5">
            <span
              aria-hidden="true"
              className="inline-block h-2.5 w-2.5 rounded-full"
              style={{ backgroundColor: 'var(--hugo-identity-teal)' }}
            />
            Daily Tokens (max {formatNumber(chart.maxTokens)})
          </span>
        </div>
      </div>

      <svg
        viewBox={`0 0 ${chart.width} ${chart.height}`}
        role="img"
        aria-label="Daily server cost and token activity chart"
        className="w-full overflow-visible"
        style={{ maxHeight: '220px' }}
      >
        {/* Horizontal gridlines */}
        {[0, 0.5, 1].map((frac) => {
          const y = chart.padTop + chart.innerH * (1 - frac);
          const costVal = Math.round(chart.maxCost * frac);
          return (
            <g key={frac}>
              <line
                x1={chart.padLeft}
                x2={chart.width - chart.padRight}
                y1={y}
                y2={y}
                stroke="var(--hugo-fill-border)"
                strokeDasharray={frac === 0 ? undefined : '3 3'}
                strokeWidth="1"
              />
              <text
                x={chart.padLeft - 6}
                y={y + 3}
                textAnchor="end"
                fontSize="10"
                fill="var(--hugo-ink-muted)"
              >
                {formatCentsUsd(costVal)}
              </text>
            </g>
          );
        })}

        {/* Cost bars */}
        {chart.points.map((p) => (
          <g key={p.pt.date}>
            <rect
              x={p.barX}
              y={p.barY}
              width={p.barW}
              height={p.barH}
              rx={3}
              fill="var(--hugo-identity-indigo)"
              fillOpacity={0.78}
            >
              <title>
                {`${p.pt.date}: ${formatCentsUsd(p.pt.cost_cents)} · ${formatNumber(p.pt.tokens)} tokens · ${p.pt.task_count} tasks`}
              </title>
            </rect>
          </g>
        ))}

        {/* Token trend polyline */}
        {chart.points.length > 1 && (
          <path
            d={chart.tokenPath}
            fill="none"
            stroke="var(--hugo-identity-teal)"
            strokeWidth="2"
            strokeLinejoin="round"
            strokeLinecap="round"
          />
        )}

        {/* Token dots & X-axis labels */}
        {chart.points.map((p, idx) => (
          <g key={`pt-${p.pt.date}`}>
            <circle
              cx={p.xCenter}
              cy={p.tokenY}
              r={3}
              fill="var(--hugo-identity-teal)"
            >
              <title>
                {`${p.pt.date}: ${formatNumber(p.pt.tokens)} tokens (${p.pt.task_count} tasks, ${p.pt.error_count} errors)`}
              </title>
            </circle>
            {(idx % labelStep === 0 || idx === chart.points.length - 1) && (
              <text
                x={p.xCenter}
                y={chart.height - 8}
                textAnchor="middle"
                fontSize="10"
                fill="var(--hugo-ink-muted)"
              >
                {p.pt.date.slice(5)}
              </text>
            )}
          </g>
        ))}
      </svg>
    </div>
  );
}

/**
 * S59 — Bot Server & Fleet Node Details (`/devices/$deviceId`, `CR-035`).
 */
export function DeviceDetailsRoute({ deviceId }: DeviceDetailsRouteProps) {
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();
  const canRead = hasPermission('device', 'read');

  const [days, setDays] = useState<RangeDays>(14);
  const [actionError, setActionError] = useState<string | null>(null);
  const [actionNotice, setActionNotice] = useState<string | null>(null);

  const detailsQuery = useDeviceDetailsQuery(deviceId, days, permissionsLoaded && canRead && online);
  const revokeMutation = useRevokeDeviceMutation();

  if (permissionsLoaded && !canRead) {
    return (
      <section data-testid="screen-device-details" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view device details."
          />
        </div>
      </section>
    );
  }

  const data = detailsQuery.data;
  const device = data?.device;
  const status = device ? deviceStatusMeta(device) : null;

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!permissionsLoaded) {
    lifecycle = 'loading';
  } else if (!online && !data) {
    lifecycle = 'offline';
  } else if (detailsQuery.isLoading && !data) {
    lifecycle = 'loading';
  } else if (detailsQuery.isError && !data) {
    lifecycle = 'error';
  } else if (!data || !device) {
    lifecycle = 'empty';
  }

  const handleRevoke = async () => {
    if (!device?.id) return;
    setActionError(null);
    setActionNotice(null);
    try {
      await revokeMutation.mutateAsync(device.id);
      setActionNotice(`Revoked "${device.name || device.id}".`);
      void detailsQuery.refetch();
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Unable to revoke device.');
    }
  };

  return (
    <section data-testid="screen-device-details" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div className="space-y-1">
          <div className="flex flex-wrap items-center gap-2">
            <Link
              to="/devices"
              data-testid="device-details-back"
              className="hugo-focus-ring hugo-transition inline-flex items-center border text-xs font-medium"
              style={{
                borderColor: 'var(--hugo-fill-border-strong)',
                backgroundColor: 'var(--hugo-fill-control)',
                color: 'var(--hugo-ink-primary)',
                borderRadius: 'var(--hugo-radius-md)',
                paddingInline: '14px',
                paddingBlock: '6px',
              }}
            >
              ← Back to Org Fleet
            </Link>
            {status && (
              <StatusPill
                data-testid="device-details-status-pill"
                tone={status.tone}
                label={status.label}
              />
            )}
            <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Connected' : 'Offline'} />
          </div>
          <h1 className="m-0 pt-1 text-xl font-semibold">
            {device ? (
              <EntityLabel id={device.id ?? deviceId} displayName={device.name} fallbackLabel="Bot Server" />
            ) : (
              'Bot Server & Fleet Node Details'
            )}
          </h1>
          <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Attribution, current-period HUGO Cloud cost, active tasks, daily usage charts, and recent activity history.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="outline"
            size="sm"
            data-testid="device-details-refresh"
            style={{ paddingInline: '14px' }}
            disabled={!online || detailsQuery.isFetching}
            onClick={() => void detailsQuery.refetch()}
          >
            {detailsQuery.isFetching ? 'Refreshing…' : 'Refresh'}
          </Button>
          {device && status && !status.revoked && (
            <PermissionGate require={{ obj: 'device', act: 'admin' }}>
              <Button
                variant="danger"
                size="sm"
                data-testid="device-details-revoke"
                style={{ paddingInline: '14px' }}
                disabled={!online || revokeMutation.isPending}
                onClick={() => void handleRevoke()}
              >
                {revokeMutation.isPending ? 'Revoking…' : 'Revoke server'}
              </Button>
            </PermissionGate>
          )}
        </div>
      </header>

      {actionNotice && (
        <Card data-testid="device-details-notice" role="status">
          <CardContent className="flex items-center gap-2 py-3 text-sm">
            <StatusPill tone="ok" label="Updated" />
            <span>{actionNotice}</span>
          </CardContent>
        </Card>
      )}

      {actionError && (
        <Card data-testid="device-details-action-error" role="alert">
          <CardContent className="flex items-center gap-2 py-3 text-sm">
            <StatusPill tone="error" label="Action failed" />
            <span>{actionError}</span>
          </CardContent>
        </Card>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="Device not found"
        emptyDescription="This bot server or fleet node could not be located in your organization."
        errorMessage={detailsQuery.error?.message ?? 'Unable to load device details.'}
        onRetry={() => void detailsQuery.refetch()}
        retryTestId="device-details-retry"
      >
        {data && device && (
          <div className="space-y-4">
            {/* Attribution & Metadata Card */}
            <Card data-testid="device-details-attribution-card">
              <CardHeader>
                <div>
                  <CardTitle>Node Identity &amp; Ownership</CardTitle>
                  <CardDescription>
                    {(device.kind || 'device').toUpperCase()}
                    {device.version ? ` · v${device.version}` : ''}
                    {device.endpoint_kind ? ` · ${device.endpoint_kind}` : ''}
                  </CardDescription>
                </div>
                {typeof device.latest_pipeline_prompt_version === 'number' &&
                  device.latest_pipeline_prompt_version > 0 && (
                    <StatusPill
                      tone="info"
                      label={`Pipeline & Prompts v${device.latest_pipeline_prompt_version}`}
                    />
                  )}
              </CardHeader>
              <CardContent>
                <div className="grid grid-cols-1 gap-4 text-sm sm:grid-cols-2 lg:grid-cols-4">
                  <div data-testid="device-details-created-by">
                    <div className="text-xs uppercase tracking-wide" style={{ color: 'var(--hugo-ink-muted)' }}>
                      Created by
                    </div>
                    <div className="mt-1 font-medium">
                      <EntityLabel
                        id={device.created_by_user_id ?? device.created_by_email ?? ''}
                        displayName={device.created_by_display_name || device.created_by_email || 'Unknown'}
                        fallbackLabel="Member"
                      />
                    </div>
                    {device.created_by_email && (
                      <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        {device.created_by_email}
                      </div>
                    )}
                  </div>

                  <div data-testid="device-details-run-by">
                    <div className="text-xs uppercase tracking-wide" style={{ color: 'var(--hugo-ink-muted)' }}>
                      Run by
                    </div>
                    <div className="mt-1 font-medium">
                      <EntityLabel
                        id={device.run_by_user_id ?? device.run_by_email ?? ''}
                        displayName={device.run_by_display_name || device.run_by_email || 'Unknown'}
                        fallbackLabel="Member"
                      />
                    </div>
                    {device.run_by_email && (
                      <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        {device.run_by_email}
                      </div>
                    )}
                  </div>

                  <div data-testid="device-details-created-at">
                    <div className="text-xs uppercase tracking-wide" style={{ color: 'var(--hugo-ink-muted)' }}>
                      Created at
                    </div>
                    <div className="mt-1 font-mono text-xs">{device.created_at || '—'}</div>
                  </div>

                  <div>
                    <div className="text-xs uppercase tracking-wide" style={{ color: 'var(--hugo-ink-muted)' }}>
                      Last heartbeat / seen
                    </div>
                    <div className="mt-1 font-mono text-xs">{device.last_seen_at || '—'}</div>
                  </div>
                </div>
              </CardContent>
            </Card>

            {/* KPI Summary Row */}
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4" data-testid="device-details-kpis">
              <Card>
                <CardHeader>
                  <CardTitle>Current Period Cost</CardTitle>
                  <CardDescription className="font-mono text-xl font-semibold" data-testid="device-details-cost">
                    {formatCentsUsd(data.current_cost_cents)}
                  </CardDescription>
                </CardHeader>
                <CardContent className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  {data.current_period_start.slice(0, 10)} → {data.current_period_end.slice(0, 10)}
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle>Current Period Tokens</CardTitle>
                  <CardDescription className="font-mono text-xl font-semibold" data-testid="device-details-tokens">
                    {formatNumber(data.current_tokens)}
                  </CardDescription>
                </CardHeader>
                <CardContent className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Attributed across runs on this server
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle>Active Tasks</CardTitle>
                  <CardDescription className="font-mono text-xl font-semibold" data-testid="device-details-active-tasks">
                    {data.active_task_count}
                  </CardDescription>
                </CardHeader>
                <CardContent className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  {data.total_task_count} total recent tasks tracked
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle>Credential Status</CardTitle>
                  <CardDescription className="font-mono text-xs">
                    {device.expires_at ? `Expires ${device.expires_at.slice(0, 10)}` : 'Active'}
                  </CardDescription>
                </CardHeader>
                <CardContent className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  {device.token_class || 'device credential'}
                </CardContent>
              </Card>
            </div>

            {/* Daily Activity Graph */}
            <Card>
              <CardHeader className="flex flex-wrap items-center justify-between gap-3">
                <div>
                  <CardTitle>Daily Cost &amp; Token Activity</CardTitle>
                  <CardDescription>
                    Day-by-day server spend and token throughput over the selected window.
                  </CardDescription>
                </div>
                <div className="flex items-center gap-1.5" role="group" aria-label="Activity chart window">
                  {RANGE_OPTIONS.map((opt) => (
                    <Button
                      key={opt}
                      size="sm"
                      variant={days === opt ? 'primary' : 'outline'}
                      data-testid={`device-details-range-${opt}`}
                      style={{ paddingInline: '12px' }}
                      onClick={() => setDays(opt)}
                    >
                      {opt}d
                    </Button>
                  ))}
                </div>
              </CardHeader>
              <CardContent>
                <DeviceDailyActivityChart series={data.daily_series} />
              </CardContent>
            </Card>

            {/* Active & Recent Tasks */}
            <Card data-testid="device-details-tasks-card">
              <CardHeader>
                <CardTitle>Active &amp; Recent Tasks</CardTitle>
                <CardDescription>
                  Named tasks running or recently completed on this bot server.
                </CardDescription>
              </CardHeader>
              <CardContent>
                {data.current_tasks.length === 0 ? (
                  <p className="m-0 py-4 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    No tasks have executed on this server yet.
                  </p>
                ) : (
                  <div className="overflow-x-auto">
                    <table className="min-w-full border-collapse text-left text-xs" data-testid="device-details-tasks-table">
                      <thead>
                        <tr
                          className="border-b uppercase tracking-wide"
                          style={{
                            borderColor: 'var(--hugo-fill-border)',
                            color: 'var(--hugo-ink-secondary)',
                          }}
                        >
                          <th className="px-2.5 py-2">Task</th>
                          <th className="px-2.5 py-2">Bot</th>
                          <th className="px-2.5 py-2">Status</th>
                          <th className="px-2.5 py-2 text-right">Tokens</th>
                          <th className="px-2.5 py-2 text-right">Cost</th>
                          <th className="px-2.5 py-2">Started</th>
                        </tr>
                      </thead>
                      <tbody>
                        {data.current_tasks.map((task) => {
                          const meta = taskStatusTone(task.status);
                          return (
                            <tr
                              key={task.id}
                              data-testid={`device-task-row-${task.id}`}
                              className="border-b"
                              style={{ borderColor: 'var(--hugo-fill-border)' }}
                            >
                              <td className="px-2.5 py-2 font-medium">
                                <EntityLabel
                                  id={task.id}
                                  displayName={task.task_name}
                                  fallbackLabel="Task"
                                />
                              </td>
                              <td className="px-2.5 py-2">
                                <EntityLabel
                                  id={task.bot_id}
                                  displayName={task.bot_name}
                                  fallbackLabel="Bot"
                                />
                              </td>
                              <td className="px-2.5 py-2">
                                <StatusPill tone={meta.tone} label={meta.label} />
                              </td>
                              <td className="px-2.5 py-2 text-right font-mono">
                                {formatNumber(task.tokens)}
                              </td>
                              <td className="px-2.5 py-2 text-right font-mono font-semibold">
                                {formatCentsUsd(task.cost_cents)}
                              </td>
                              <td className="px-2.5 py-2 font-mono">
                                {task.started_at || '—'}
                              </td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>
                )}
              </CardContent>
            </Card>

            {/* Recent History Timeline */}
            <Card data-testid="device-details-history-card">
              <CardHeader>
                <CardTitle>Recent Activity &amp; Lifecycle History</CardTitle>
                <CardDescription>
                  Chronological log of task runs, heartbeats, and server lifecycle events.
                </CardDescription>
              </CardHeader>
              <CardContent>
                {data.history.length === 0 ? (
                  <p className="m-0 py-4 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    No recent history events recorded.
                  </p>
                ) : (
                  <ul className="m-0 list-none space-y-2 p-0" data-testid="device-details-history-list">
                    {data.history.map((ev) => {
                      const kind = historyKindMeta(ev.kind);
                      return (
                        <li
                          key={ev.id}
                          className="flex flex-wrap items-start justify-between gap-2 rounded-md border p-3 text-xs"
                          style={{ borderColor: 'var(--hugo-fill-border)' }}
                        >
                          <div className="space-y-1">
                            <div className="flex flex-wrap items-center gap-2">
                              <StatusPill tone={kind.tone} label={kind.label} />
                              <strong className="text-sm">{ev.title}</strong>
                            </div>
                            {ev.detail && (
                              <p className="m-0" style={{ color: 'var(--hugo-ink-secondary)' }}>
                                {ev.detail}
                              </p>
                            )}
                            {(ev.actor_name || ev.actor_email) && (
                              <div style={{ color: 'var(--hugo-ink-muted)' }}>
                                Actor: {ev.actor_name || ev.actor_email}
                                {ev.actor_email && ev.actor_name && ev.actor_name !== ev.actor_email
                                  ? ` (${ev.actor_email})`
                                  : ''}
                              </div>
                            )}
                          </div>
                          <div className="flex flex-col items-end gap-1">
                            <span className="font-mono" style={{ color: 'var(--hugo-ink-muted)' }}>
                              {ev.at}
                            </span>
                            {ev.status && (
                              <StatusPill tone={taskStatusTone(ev.status).tone} label={ev.status} />
                            )}
                          </div>
                        </li>
                      );
                    })}
                  </ul>
                )}
              </CardContent>
            </Card>
          </div>
        )}
      </ScreenState>
    </section>
  );
}

export default DeviceDetailsRoute;
