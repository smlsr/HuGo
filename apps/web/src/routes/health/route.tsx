import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { useApiClient } from '../../app/api';
import { PermissionGate, useOnlineStatus } from '../../app/auth';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import { formatUptime } from '../../lib/buildinfo';
import {
  FLEET_HEALTH_QUERY_KEY,
  UI_BUILD_INFO,
  WEB_HEALTH_QUERY_KEY,
  fetchFleetHealthReport,
  fetchWebHealth,
  formatServiceStatusLabel,
  isServiceUp,
  isUnreachable,
  mergeWebHealthIntoReport,
  type ServiceHealth,
  type UiBuildInfo,
} from './queries';

const HEALTH_REFRESH_INTERVAL_MS = 30_000;

export interface HealthRouteProps {
  buildInfo?: UiBuildInfo;
  /** Optional lifecycle override for deterministic state rendering tests. */
  forcedState?: ScreenLifecycleState;
  /** Disable automatic background polling when needed in unit tests. */
  refetchIntervalMs?: number | false;
}

function statusToneFor(status: string): StatusTone {
  const normalized = status.toLowerCase();
  if (normalized === 'ok' || normalized === 'up' || normalized === 'ready') {
    return 'ok';
  }
  if (normalized === 'down') {
    return 'error';
  }
  return 'warn';
}

function ServiceHealthRow({ row, testId }: { row: ServiceHealth; testId: string }) {
  const drifted = isServiceUp(row.status) && !row.versionMatch;
  const runtimeLabel = row.go
    ? `${row.go} · ${formatUptime(row.uptimeSec)}${row.latencyMs !== undefined ? ` (${row.latencyMs}ms)` : ''}`
    : '—';

  return (
    <tr
      data-testid={testId}
      className="border-b"
      style={{
        borderColor: 'var(--hugo-fill-border)',
        backgroundColor: drifted ? 'var(--hugo-status-warn-surface)' : undefined,
      }}
    >
      <td className="px-3 py-2.5 font-mono text-sm font-medium">{row.service}</td>
      <td className="px-3 py-2.5 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
        {row.program} · {row.module} ({row.kind})
      </td>
      <td className="px-3 py-2.5">
        <StatusPill
          tone={statusToneFor(row.status)}
          label={formatServiceStatusLabel(row.status)}
        />
      </td>
      <td className="px-3 py-2.5 font-mono text-xs">{row.version}</td>
      <td className="px-3 py-2.5 font-mono text-xs">{row.build ? `#${row.build}` : '—'}</td>
      <td className="px-3 py-2.5 font-mono text-xs" title={row.hash ?? row.shortHash ?? ''}>
        {row.shortHash ?? '—'}
      </td>
      <td className="px-3 py-2.5 font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
        {row.buildDate ?? '—'}
      </td>
      <td className="px-3 py-2.5 font-mono text-xs">{runtimeLabel}</td>
      <td className="px-3 py-2.5">
        <StatusPill
          tone={row.versionMatch ? 'ok' : 'warn'}
          label={row.versionMatch ? 'MATCH' : 'DRIFT'}
        />
      </td>
    </tr>
  );
}

/**
 * S21 — System Health & Build Versions (`/health` and `/admin/system/health`, `WEB-HEALTH`).
 *
 * Binds to `getFleetHealth` (`GET /api/v1/healthz?all=true`) and `/healthz` web probe,
 * displays build-time stamped `UI_BUILD_INFO` (`VERSIONING.md` §V5), supports all 5 states,
 * and gates operator drill-down actions strictly via Casbin `getMyPermissions`.
 */
export function HealthRoute({
  buildInfo = UI_BUILD_INFO,
  forcedState,
  refetchIntervalMs = HEALTH_REFRESH_INTERVAL_MS,
}: HealthRouteProps = {}) {
  const api = useApiClient();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();

  const fleetQuery = useQuery({
    queryKey: [...FLEET_HEALTH_QUERY_KEY, 'detail'] as const,
    enabled: forcedState === undefined && online,
    queryFn: async ({ signal }) => {
      const result = await fetchFleetHealthReport(api, signal);
      queryClient.setQueryData(FLEET_HEALTH_QUERY_KEY, result.report);
      return result;
    },
    refetchInterval: refetchIntervalMs,
    staleTime: 0,
  });

  const webHealthQuery = useQuery({
    queryKey: WEB_HEALTH_QUERY_KEY,
    enabled: forcedState === undefined && online,
    queryFn: ({ signal }) => fetchWebHealth(signal),
    refetchInterval: refetchIntervalMs,
    staleTime: 0,
  });

  const handleRefresh = () => {
    void Promise.all([
      fleetQuery.refetch(),
      webHealthQuery.refetch(),
      queryClient.invalidateQueries({ queryKey: FLEET_HEALTH_QUERY_KEY }),
    ]);
  };

  const rawReport = fleetQuery.data?.report;
  const report = rawReport
    ? mergeWebHealthIntoReport(rawReport, webHealthQuery.data ?? null, buildInfo)
    : undefined;

  const isRefreshing = fleetQuery.isFetching || webHealthQuery.isFetching;

  const resolvedState: ScreenLifecycleState = (() => {
    if (forcedState !== undefined) return forcedState;
    if (!online) return 'offline';
    if (fleetQuery.isPending) return 'loading';
    if (fleetQuery.isError || !report) return 'error';
    if (report.services.length === 0 && (report.runnerd?.length ?? 0) === 0) return 'empty';
    return 'ready';
  })();

  const backendUnreachable = report !== undefined && isUnreachable(report);
  const corpusRow = report?.services.find((row) => row.service === 'computer-image');
  const pluginsRow = report?.services.find((row) => row.service === 'plugins-bundle');
  const driftedRows =
    report?.services.filter((row) => isServiceUp(row.status) && !row.versionMatch) ?? [];

  const fleetStatus = report
    ? report.allUp
      ? 'ok'
      : report.status === 'down'
        ? 'down'
        : 'degraded'
    : 'down';

  const corpusHealthy =
    corpusRow !== undefined &&
    isServiceUp(corpusRow.status) &&
    corpusRow.versionMatch &&
    (pluginsRow === undefined || (isServiceUp(pluginsRow.status) && pluginsRow.versionMatch)) &&
    Boolean(report?.schemaVersion);

  const headerPill: { tone: StatusTone; label: string } = (() => {
    switch (resolvedState) {
      case 'loading':
        return { tone: 'info', label: 'Loading' };
      case 'offline':
        return { tone: 'warn', label: 'Offline' };
      case 'error':
        return { tone: 'error', label: 'Error' };
      case 'empty':
        return { tone: 'idle', label: 'Empty' };
      case 'ready':
        return {
          tone: statusToneFor(fleetStatus),
          label: formatServiceStatusLabel(fleetStatus),
        };
      default: {
        const _exhaustive: never = resolvedState;
        return _exhaustive;
      }
    }
  })();

  return (
    <main
      data-testid="system-health-page"
      className="mx-auto w-full max-w-7xl space-y-6 px-4 py-6 sm:px-6 lg:px-8"
    >
      <header
        data-testid="system-health-header"
        className="flex flex-wrap items-start justify-between gap-4"
      >
        <div>
          <h1 className="m-0 text-2xl font-semibold">System Health &amp; Build Versions</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Live linker build info (Major.Minor.Rel.Build.Hash), runtime status, and version parity across fleet services.
          </p>
          {report && (
            <p className="mt-1 font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
              Checked {report.checkedAt} · auto refresh 30 s · server cache 5 s
            </p>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            tone={headerPill.tone}
            label={headerPill.label}
            data-testid="system-health-status-pill"
          />
          <PermissionGate require={{ obj: 'platform', act: 'read' }}>
            <Link
              to="/operator"
              data-testid="health-open-operator"
              className="hugo-focus-ring hugo-transition inline-flex items-center border px-3 py-1.5 text-sm font-medium"
              style={{
                borderColor: 'var(--hugo-fill-border-strong)',
                backgroundColor: 'var(--hugo-fill-control)',
                color: 'var(--hugo-ink-primary)',
                borderRadius: 'var(--hugo-radius-md)',
              }}
            >
              Operator console
            </Link>
          </PermissionGate>
          <Button
            type="button"
            variant="default"
            data-testid="system-health-refresh"
            disabled={!online || isRefreshing}
            onClick={handleRefresh}
          >
            {isRefreshing ? 'Refreshing…' : 'Refresh health'}
          </Button>
        </div>
      </header>

      {backendUnreachable && (
        <Card data-testid="system-health-unreachable" role="alert">
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <StatusPill tone="error" label="Unreachable" />
            <span>
              Backend unreachable — every service without a direct probe is shown as down until the
              API answers again.
            </span>
          </div>
        </Card>
      )}

      <ScreenState
        state={resolvedState}
        emptyTitle="No fleet services reported"
        emptyDescription="The fleet registry returned zero service rows for this environment."
        errorMessage={
          fleetQuery.error instanceof Error
            ? fleetQuery.error.message
            : 'Unable to load system health report.'
        }
        onRetry={handleRefresh}
        retryTestId="system-health-retry"
      >
        {resolvedState === 'offline' ? (
          <div className="space-y-3 pt-2">
            <p className="m-0 font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
              Local UI bundle: v{buildInfo.version} (Build #{buildInfo.build} · Commit {buildInfo.shortHash})
            </p>
            <Button
              type="button"
              size="sm"
              data-testid="system-health-retry"
              onClick={handleRefresh}
            >
              Retry probes
            </Button>
          </div>
        ) : (
          report && (
            <div className="space-y-6">
              <section
                data-testid="system-health-cards"
                className="grid grid-cols-1 gap-4 md:grid-cols-3"
              >
                <Card data-testid="health-card-ui">
                  <CardHeader>
                    <div className="flex items-center justify-between gap-2">
                      <CardTitle>Web UI Bundle</CardTitle>
                      <StatusPill tone="ok" label="UP" />
                    </div>
                    <CardDescription className="font-mono text-base font-semibold">
                      {buildInfo.version}
                    </CardDescription>
                  </CardHeader>
                  <CardContent>
                    <p className="m-0 font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Build #{buildInfo.build} · Commit {buildInfo.shortHash} · Built {buildInfo.buildDate}
                    </p>
                  </CardContent>
                </Card>

                <Card data-testid="health-card-fleet">
                  <CardHeader>
                    <div className="flex items-center justify-between gap-2">
                      <CardTitle>Backend Fleet Reference</CardTitle>
                      <StatusPill
                        tone={statusToneFor(fleetStatus)}
                        label={formatServiceStatusLabel(fleetStatus)}
                      />
                    </div>
                    <CardDescription className="font-mono text-base font-semibold">
                      {report.version}
                    </CardDescription>
                  </CardHeader>
                  <CardContent>
                    <p
                      data-testid="health-card-fleet-summary"
                      className="m-0 font-mono text-xs"
                      style={{ color: 'var(--hugo-ink-secondary)' }}
                    >
                      {report.upServices}/{report.totalServices} services up · {report.matchedServices}/{report.totalServices} version-aligned · Mode {report.mode}
                    </p>
                  </CardContent>
                </Card>

                <Card data-testid="health-card-corpus">
                  <CardHeader>
                    <div className="flex items-center justify-between gap-2">
                      <CardTitle>Computer Image, Plugins &amp; Schema</CardTitle>
                      <StatusPill
                        tone={corpusHealthy ? 'ok' : 'warn'}
                        label={corpusHealthy ? 'UP' : 'DEGRADED'}
                      />
                    </div>
                    <CardDescription className="font-mono text-base font-semibold">
                      {corpusRow?.version ?? 'unreachable'}
                    </CardDescription>
                  </CardHeader>
                  <CardContent>
                    <p className="m-0 font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Plugins bundle {pluginsRow?.shortHash ?? '—'} · Schema v{report.schemaVersion ?? '—'} · Built {corpusRow?.buildDate ?? '—'}
                    </p>
                  </CardContent>
                </Card>
              </section>

              {driftedRows.length > 0 && (
                <Card data-testid="system-health-drift-note" role="status">
                  <div className="space-y-1 text-xs">
                    <StatusPill tone="warn" label="Version drift detected" />
                    {driftedRows.map((row) => (
                      <p key={row.service} className="m-0">
                        <span className="font-mono font-semibold">{row.service}</span> runs build #
                        {row.build ?? '0'} ({row.shortHash ?? 'dev'}); reference is #
                        {report.build ?? buildInfo.build} ({report.shortHash ?? buildInfo.shortHash}).
                      </p>
                    ))}
                  </div>
                </Card>
              )}

              <Card>
                <CardHeader>
                  <CardTitle>Service health and versions</CardTitle>
                  <CardDescription>
                    Every registered service checked against the fleet reference build.
                  </CardDescription>
                </CardHeader>
                <CardContent>
                  <div className="overflow-x-auto">
                    <table
                      data-testid="system-health-table"
                      aria-label="Service health and versions"
                      className="min-w-full border-collapse text-left text-sm"
                    >
                      <thead>
                        <tr
                          className="border-b text-xs uppercase tracking-wide"
                          style={{
                            borderColor: 'var(--hugo-fill-border)',
                            color: 'var(--hugo-ink-secondary)',
                          }}
                        >
                          <th className="px-3 py-2">Service</th>
                          <th className="px-3 py-2">Program / Module</th>
                          <th className="px-3 py-2">Status</th>
                          <th className="px-3 py-2">Version</th>
                          <th className="px-3 py-2">Build</th>
                          <th className="px-3 py-2">Commit</th>
                          <th className="px-3 py-2">Build Date</th>
                          <th className="px-3 py-2">Runtime &amp; Uptime</th>
                          <th className="px-3 py-2">Parity</th>
                        </tr>
                      </thead>
                      <tbody>
                        {report.services.map((row) => (
                          <ServiceHealthRow
                            key={row.service}
                            row={row}
                            testId={`health-row-${row.service}`}
                          />
                        ))}
                      </tbody>
                      {report.runnerd && report.runnerd.length > 0 && (
                        <tbody data-testid="system-health-runnerd">
                          <tr
                            className="border-b text-xs font-medium"
                            style={{
                              borderColor: 'var(--hugo-fill-border)',
                              color: 'var(--hugo-ink-secondary)',
                            }}
                          >
                            <td colSpan={9} className="px-3 py-2">
                              Heartbeat agents · from last heartbeat (ok if &lt; 60 s)
                            </td>
                          </tr>
                          {report.runnerd.map((row) => (
                            <ServiceHealthRow
                              key={row.service}
                              row={row}
                              testId={`health-row-runnerd-${row.service}`}
                            />
                          ))}
                        </tbody>
                      )}
                    </table>
                  </div>
                </CardContent>
              </Card>

              <p className="m-0 font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                Response headers: X-Hugo-Version: {fleetQuery.data?.apiVersionHeader ?? buildInfo.version} · X-Hugo-Commit: {fleetQuery.data?.apiCommitHeader ?? buildInfo.shortHash}
              </p>
            </div>
          )
        )}
      </ScreenState>
    </main>
  );
}
