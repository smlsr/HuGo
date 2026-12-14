import { useMemo } from 'react';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  EntityLabel,
  StatusPill,
  type StatusTone,
} from '../../components/ui';
import type { EntitlementUsageTrendsResponse } from './queries';

export const TREND_WINDOW_OPTIONS = [7, 14, 30] as const;
export type TrendWindowDays = (typeof TREND_WINDOW_OPTIONS)[number];

function formatCentsUsd(cents: number | undefined): string {
  return new Intl.NumberFormat('en-US', {
    style: 'currency',
    currency: 'USD',
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  }).format((cents ?? 0) / 100);
}

function formatCompactNumber(n: number | undefined): string {
  const val = n ?? 0;
  if (val >= 1_000_000_000) return `${(val / 1_000_000_000).toFixed(1).replace(/\.0$/, '')}B`;
  if (val >= 1_000_000) return `${(val / 1_000_000).toFixed(1).replace(/\.0$/, '')}M`;
  if (val >= 1_000) return `${(val / 1_000).toFixed(1).replace(/\.0$/, '')}K`;
  return String(val);
}

function trendBadge(pct: number): { tone: StatusTone; label: string } {
  const rounded = Math.round(pct * 10) / 10;
  if (rounded > 0) return { tone: 'warn', label: `+${rounded}%` };
  if (rounded < 0) return { tone: 'ok', label: `${rounded}%` };
  return { tone: 'idle', label: '0%' };
}

export interface UsageTrendsChartsProps {
  trends: EntitlementUsageTrendsResponse | null | undefined;
  days: TrendWindowDays;
  onChangeDays: (days: TrendWindowDays) => void;
  loading?: boolean;
}

/**
 * Inline SVG Usage, Cost & Member Utilization Graphs for S24 (`/portal/plan`, `CR-035`).
 */
export function UsageTrendsCharts({
  trends,
  days,
  onChangeDays,
  loading = false,
}: UsageTrendsChartsProps) {
  const series = trends?.daily ?? [];
  const members = trends?.members ?? [];

  const svgModel = useMemo(() => {
    const width = 660;
    const height = 200;
    const padLeft = 48;
    const padRight = 18;
    const padTop = 18;
    const padBottom = 30;
    const innerW = width - padLeft - padRight;
    const innerH = height - padTop - padBottom;

    const maxTokens = Math.max(1, ...series.map((p) => p.tokens));
    const maxCost = Math.max(1, ...series.map((p) => p.cost_cents));
    const count = Math.max(1, series.length);
    const slotW = innerW / count;
    const barW = Math.max(4, Math.min(22, slotW * 0.5));

    const pts = series.map((pt, idx) => {
      const cx = padLeft + idx * slotW + slotW / 2;
      const tokenY = padTop + innerH - (pt.tokens / maxTokens) * innerH;
      const barH = Math.max(pt.cost_cents > 0 ? 4 : 0, (pt.cost_cents / maxCost) * innerH);
      const barY = padTop + innerH - barH;
      return {
        pt,
        cx,
        tokenY,
        barX: cx - barW / 2,
        barY,
        barH,
        barW,
      };
    });

    const linePath = pts
      .map((p, idx) => `${idx === 0 ? 'M' : 'L'} ${p.cx.toFixed(1)} ${p.tokenY.toFixed(1)}`)
      .join(' ');

    const baselineY = padTop + innerH;
    const areaPath =
      pts.length > 0
        ? `${linePath} L ${pts[pts.length - 1]!.cx.toFixed(1)} ${baselineY.toFixed(1)} L ${pts[0]!.cx.toFixed(1)} ${baselineY.toFixed(1)} Z`
        : '';

    return {
      width,
      height,
      padLeft,
      padRight,
      padTop,
      innerH,
      maxTokens,
      maxCost,
      pts,
      linePath,
      areaPath,
    };
  }, [series]);

  if (!trends && !loading) {
    return null;
  }

  const tokenTrend = trendBadge(trends?.tokens_trend_pct ?? 0);
  const costTrend = trendBadge(trends?.cost_trend_pct ?? 0);
  const runsTrend = trendBadge(trends?.runs_trend_pct ?? 0);
  const labelStep = Math.max(1, Math.ceil(series.length / 6));

  return (
    <Card data-testid="plan-usage-trends-card">
      <CardHeader className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <CardTitle>Usage &amp; Cost Trends</CardTitle>
          <CardDescription>
            Period-over-period token throughput, HUGO Cloud spend, and per-member utilization over the last {days} days.
          </CardDescription>
        </div>
        <div className="flex items-center gap-1.5" role="group" aria-label="Trend window">
          {TREND_WINDOW_OPTIONS.map((opt) => (
            <Button
              key={opt}
              type="button"
              size="sm"
              variant={days === opt ? 'primary' : 'outline'}
              data-testid={`plan-trends-range-${opt}`}
              style={{ paddingInline: '12px' }}
              onClick={() => onChangeDays(opt)}
            >
              {opt}d
            </Button>
          ))}
        </div>
      </CardHeader>

      <CardContent className="space-y-5">
        {/* Period-over-period trend deltas */}
        {trends && (
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3" data-testid="plan-trends-deltas">
            <div
              className="rounded-lg border p-3"
              style={{ borderColor: 'var(--hugo-fill-border)' }}
            >
              <div className="flex items-center justify-between gap-2 text-xs">
                <span style={{ color: 'var(--hugo-ink-muted)' }}>Tokens ({days}d)</span>
                <StatusPill tone={tokenTrend.tone} label={tokenTrend.label} />
              </div>
              <div className="mt-1 font-mono text-lg font-semibold">
                {formatCompactNumber(trends.current_tokens)}
              </div>
              <div className="text-[11px]" style={{ color: 'var(--hugo-ink-secondary)' }}>
                Prev {days}d: {formatCompactNumber(trends.previous_tokens)}
              </div>
            </div>

            <div
              className="rounded-lg border p-3"
              style={{ borderColor: 'var(--hugo-fill-border)' }}
            >
              <div className="flex items-center justify-between gap-2 text-xs">
                <span style={{ color: 'var(--hugo-ink-muted)' }}>Cloud Spend ({days}d)</span>
                <StatusPill tone={costTrend.tone} label={costTrend.label} />
              </div>
              <div className="mt-1 font-mono text-lg font-semibold">
                {formatCentsUsd(trends.current_cost_cents)}
              </div>
              <div className="text-[11px]" style={{ color: 'var(--hugo-ink-secondary)' }}>
                Prev {days}d: {formatCentsUsd(trends.previous_cost_cents)}
              </div>
            </div>

            <div
              className="rounded-lg border p-3"
              style={{ borderColor: 'var(--hugo-fill-border)' }}
            >
              <div className="flex items-center justify-between gap-2 text-xs">
                <span style={{ color: 'var(--hugo-ink-muted)' }}>Metered Runs ({days}d)</span>
                <StatusPill tone={runsTrend.tone} label={runsTrend.label} />
              </div>
              <div className="mt-1 font-mono text-lg font-semibold">
                {new Intl.NumberFormat('en-US').format(trends.current_runs)}
              </div>
              <div className="text-[11px]" style={{ color: 'var(--hugo-ink-secondary)' }}>
                Prev {days}d: {new Intl.NumberFormat('en-US').format(trends.previous_runs)}
              </div>
            </div>
          </div>
        )}

        {/* Inline SVG Multi-Day Trend Chart */}
        {series.length > 0 ? (
          <div className="space-y-2" data-testid="plan-usage-trends-chart">
            <div className="flex flex-wrap items-center gap-4 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
              <span className="inline-flex items-center gap-1.5">
                <span
                  aria-hidden="true"
                  className="inline-block h-2.5 w-2.5 rounded-full"
                  style={{ backgroundColor: 'var(--hugo-identity-teal)' }}
                />
                Daily Tokens (peak {formatCompactNumber(svgModel.maxTokens)})
              </span>
              <span className="inline-flex items-center gap-1.5">
                <span
                  aria-hidden="true"
                  className="inline-block h-2.5 w-2.5 rounded-sm"
                  style={{ backgroundColor: 'var(--hugo-identity-indigo)' }}
                />
                Daily Cost (peak {formatCentsUsd(svgModel.maxCost)})
              </span>
            </div>

            <svg
              viewBox={`0 0 ${svgModel.width} ${svgModel.height}`}
              role="img"
              aria-label="Multi-day organization token and cost trend chart"
              className="w-full overflow-visible"
              style={{ maxHeight: '220px' }}
            >
              {[0, 0.5, 1].map((frac) => {
                const y = svgModel.padTop + svgModel.innerH * (1 - frac);
                return (
                  <g key={frac}>
                    <line
                      x1={svgModel.padLeft}
                      x2={svgModel.width - svgModel.padRight}
                      y1={y}
                      y2={y}
                      stroke="var(--hugo-fill-border)"
                      strokeDasharray={frac === 0 ? undefined : '3 3'}
                      strokeWidth="1"
                    />
                    <text
                      x={svgModel.padLeft - 6}
                      y={y + 3}
                      textAnchor="end"
                      fontSize="10"
                      fill="var(--hugo-ink-muted)"
                    >
                      {formatCompactNumber(Math.round(svgModel.maxTokens * frac))}
                    </text>
                  </g>
                );
              })}

              {svgModel.areaPath && (
                <path
                  d={svgModel.areaPath}
                  fill="var(--hugo-identity-teal)"
                  fillOpacity={0.14}
                />
              )}

              {svgModel.pts.map((p) => (
                <rect
                  key={`cost-${p.pt.date}`}
                  x={p.barX}
                  y={p.barY}
                  width={p.barW}
                  height={p.barH}
                  rx={3}
                  fill="var(--hugo-identity-indigo)"
                  fillOpacity={0.62}
                >
                  <title>
                    {`${p.pt.date}: ${formatCentsUsd(p.pt.cost_cents)} · ${formatCompactNumber(p.pt.tokens)} tokens · ${p.pt.runs} runs`}
                  </title>
                </rect>
              ))}

              {svgModel.pts.length > 1 && (
                <path
                  d={svgModel.linePath}
                  fill="none"
                  stroke="var(--hugo-identity-teal)"
                  strokeWidth="2.2"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                />
              )}

              {svgModel.pts.map((p, idx) => (
                <g key={`dot-${p.pt.date}`}>
                  <circle cx={p.cx} cy={p.tokenY} r={3} fill="var(--hugo-identity-teal)">
                    <title>
                      {`${p.pt.date}: ${formatCompactNumber(p.pt.tokens)} tokens (${p.pt.active_members} active members)`}
                    </title>
                  </circle>
                  {(idx % labelStep === 0 || idx === svgModel.pts.length - 1) && (
                    <text
                      x={p.cx}
                      y={svgModel.height - 8}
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
        ) : (
          <p className="m-0 py-4 text-center text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
            {loading ? 'Loading usage trends…' : 'No daily usage data recorded in this window.'}
          </p>
        )}

        {/* Member vs Team Utilization Bars */}
        {members.length > 0 && (
          <div className="space-y-2.5 border-t pt-4" style={{ borderColor: 'var(--hugo-fill-border)' }}>
            <h3 className="m-0 text-sm font-semibold">Member Utilization vs Per-Member Caps</h3>
            <div className="space-y-2" data-testid="plan-member-utilization-list">
              {members.map((m) => {
                const tokenPct = Math.min(100, Math.max(0, m.token_utilization_pct));
                const spendPct = Math.min(100, Math.max(0, m.spend_utilization_pct));
                const tone: StatusTone =
                  tokenPct >= 100 || spendPct >= 100
                    ? 'error'
                    : tokenPct >= 80 || spendPct >= 80
                      ? 'warn'
                      : 'ok';
                return (
                  <div
                    key={m.user_id}
                    data-testid={`plan-member-util-${m.user_id}`}
                    className="rounded-md border p-3 text-xs"
                    style={{ borderColor: 'var(--hugo-fill-border)' }}
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div>
                        <strong className="text-sm">
                          <EntityLabel
                            id={m.user_id}
                            displayName={m.display_name || m.email}
                            fallbackLabel="Member"
                          />
                        </strong>
                        {m.email && (
                          <span className="ml-2" style={{ color: 'var(--hugo-ink-muted)' }}>
                            {m.email}
                          </span>
                        )}
                      </div>
                      <div className="flex flex-wrap items-center gap-2 font-mono">
                        <span>{formatCompactNumber(m.tokens)} tok</span>
                        <span>·</span>
                        <span>{formatCentsUsd(m.cost_cents)}</span>
                        <span>·</span>
                        <span>{m.runs} runs</span>
                        <StatusPill
                          tone={tone}
                          label={tone === 'error' ? 'At cap' : tone === 'warn' ? 'High usage' : 'Healthy'}
                        />
                      </div>
                    </div>
                    <div className="mt-2 grid grid-cols-1 gap-2 sm:grid-cols-2">
                      <div>
                        <div className="mb-1 flex justify-between text-[11px]" style={{ color: 'var(--hugo-ink-secondary)' }}>
                          <span>Token utilization</span>
                          <span className="font-mono">{m.token_utilization_pct}%</span>
                        </div>
                        <div
                          className="h-1.5 w-full overflow-hidden rounded-full"
                          style={{ backgroundColor: 'var(--hugo-fill-muted)' }}
                        >
                          <div
                            className="h-full"
                            style={{
                              width: `${tokenPct}%`,
                              backgroundColor:
                                tokenPct >= 100
                                  ? 'var(--hugo-status-error)'
                                  : tokenPct >= 80
                                    ? 'var(--hugo-status-warn)'
                                    : 'var(--hugo-identity-teal)',
                            }}
                          />
                        </div>
                      </div>
                      <div>
                        <div className="mb-1 flex justify-between text-[11px]" style={{ color: 'var(--hugo-ink-secondary)' }}>
                          <span>Spend utilization</span>
                          <span className="font-mono">{m.spend_utilization_pct}%</span>
                        </div>
                        <div
                          className="h-1.5 w-full overflow-hidden rounded-full"
                          style={{ backgroundColor: 'var(--hugo-fill-muted)' }}
                        >
                          <div
                            className="h-full"
                            style={{
                              width: `${spendPct}%`,
                              backgroundColor:
                                spendPct >= 100
                                  ? 'var(--hugo-status-error)'
                                  : spendPct >= 80
                                    ? 'var(--hugo-status-warn)'
                                    : 'var(--hugo-identity-indigo)',
                            }}
                          />
                        </div>
                      </div>
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
