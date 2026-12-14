import { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { VersionFooter } from '../components/VersionFooter';
import {
  FLEET_HEALTH_QUERY_KEY,
  UI_BUILD_INFO,
  WEB_HEALTH_QUERY_KEY,
  fetchFleetHealth,
  fetchWebHealth,
  formatUptime,
  isUnreachable,
  mergeWebHealthIntoReport,
  type FleetHealthClient,
  type FleetServiceRow,
  type UiBuildInfo,
} from '../lib/buildinfo';

const HEALTH_REFRESH_INTERVAL_MS = 30_000;

function formatStatusBadge(status: string): { label: string; className: string } {
  const normalized = status.toLowerCase();
  if (normalized === 'ok' || normalized === 'up' || normalized === 'ready') {
    return {
      label: 'UP',
      className: 'border-emerald-500/40 bg-emerald-500/15 text-emerald-300',
    };
  }
  if (normalized === 'down') {
    return {
      label: 'DOWN',
      className: 'border-rose-500/40 bg-rose-500/15 text-rose-300',
    };
  }
  return {
    label: status.toUpperCase(),
    className: 'border-amber-500/40 bg-amber-500/15 text-amber-200',
  };
}

function isUpStatus(status: string): boolean {
  const normalized = status.toLowerCase();
  return normalized === 'ok' || normalized === 'up' || normalized === 'ready';
}

function ServiceRow({
  row,
  testId,
}: {
  row: FleetServiceRow;
  testId: string;
}) {
  const statusBadge = formatStatusBadge(row.status);
  const drifted = isUpStatus(row.status) && !row.versionMatch;
  const runtimeLabel = row.go
    ? `${row.go} · ${formatUptime(row.uptimeSec)}${row.latencyMs !== undefined ? ` (${row.latencyMs}ms)` : ''}`
    : '—';

  return (
    <tr
      data-testid={testId}
      className={drifted ? 'bg-amber-500/5 border-b border-slate-800' : 'border-b border-slate-800'}
    >
      <td className="px-3 py-2.5 font-mono text-sm font-medium text-slate-100">{row.service}</td>
      <td className="px-3 py-2.5 text-xs text-slate-300">
        {row.program} · {row.module} ({row.kind})
      </td>
      <td className="px-3 py-2.5">
        <span
          className={`inline-flex items-center rounded-full border px-3 py-1 text-xs font-semibold ${statusBadge.className}`}
        >
          {statusBadge.label}
        </span>
      </td>
      <td className="px-3 py-2.5 font-mono text-xs text-slate-200">{row.version}</td>
      <td className="px-3 py-2.5 font-mono text-xs text-slate-300">
        {row.build ? `#${row.build}` : '—'}
      </td>
      <td className="px-3 py-2.5 font-mono text-xs text-slate-300" title={row.hash ?? row.shortHash ?? ''}>
        {row.shortHash ?? '—'}
      </td>
      <td className="px-3 py-2.5 font-mono text-xs text-slate-400">{row.buildDate ?? '—'}</td>
      <td className="px-3 py-2.5 font-mono text-xs text-slate-300">{runtimeLabel}</td>
      <td className="px-3 py-2.5">
        <span
          className={
            row.versionMatch
              ? 'inline-flex items-center rounded-full border border-emerald-500/40 bg-emerald-500/15 px-3 py-1 text-xs font-semibold text-emerald-300'
              : 'inline-flex items-center rounded-full border border-amber-500/40 bg-amber-500/15 px-3 py-1 text-xs font-semibold text-amber-200'
          }
        >
          {row.versionMatch ? 'MATCH' : 'DRIFT'}
        </span>
      </td>
    </tr>
  );
}

export interface HealthPageProps {
  buildInfo?: UiBuildInfo;
  client?: FleetHealthClient;
}

export function HealthPage({
  buildInfo = UI_BUILD_INFO,
  client,
}: HealthPageProps) {
  const [online, setOnline] = useState<boolean>(
    typeof navigator === 'undefined' ? true : navigator.onLine,
  );

  useEffect(() => {
    const onOnline = () => setOnline(true);
    const onOffline = () => setOnline(false);
    window.addEventListener('online', onOnline);
    window.addEventListener('offline', onOffline);
    return () => {
      window.removeEventListener('online', onOnline);
      window.removeEventListener('offline', onOffline);
    };
  }, []);

  const fleetQuery = useQuery({
    queryKey: FLEET_HEALTH_QUERY_KEY,
    queryFn: ({ signal }) => fetchFleetHealth(signal, client),
    refetchInterval: HEALTH_REFRESH_INTERVAL_MS,
    staleTime: 0,
  });

  const webHealthQuery = useQuery({
    queryKey: WEB_HEALTH_QUERY_KEY,
    queryFn: ({ signal }) => fetchWebHealth(signal),
    refetchInterval: HEALTH_REFRESH_INTERVAL_MS,
    staleTime: 0,
  });

  const handleRefresh = () => {
    void Promise.all([fleetQuery.refetch(), webHealthQuery.refetch()]);
  };

  const isLoading = fleetQuery.isPending || webHealthQuery.isPending;
  const isRefreshing = fleetQuery.isFetching || webHealthQuery.isFetching;
  const rawReport = fleetQuery.data;
  const report = rawReport
    ? mergeWebHealthIntoReport(rawReport, webHealthQuery.data ?? null, buildInfo)
    : undefined;

  const backendUnreachable = report !== undefined && isUnreachable(report);
  const corpusRow = report?.services.find((row) => row.service === 'computer-image');
  const pluginsRow = report?.services.find((row) => row.service === 'plugins-bundle');
  const driftedRows =
    report?.services.filter((row) => isUpStatus(row.status) && !row.versionMatch) ?? [];

  const fleetBadge = report
    ? report.allUp
      ? formatStatusBadge('up')
      : report.status === 'down'
        ? formatStatusBadge('down')
        : formatStatusBadge('degraded')
    : formatStatusBadge('down');

  const corpusHealthy =
    corpusRow !== undefined &&
    isUpStatus(corpusRow.status) &&
    corpusRow.versionMatch &&
    (pluginsRow === undefined || (isUpStatus(pluginsRow.status) && pluginsRow.versionMatch)) &&
    Boolean(report?.schemaVersion);
  const corpusBadge = formatStatusBadge(corpusHealthy ? 'up' : 'degraded');

  return (
    <main
      data-testid="system-health-page"
      className="mx-auto max-w-7xl px-4 py-8 text-slate-100 sm:px-6 lg:px-8"
    >
      <header
        data-testid="system-health-header"
        className="mb-6 flex flex-wrap items-start justify-between gap-4"
      >
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-white">
            System Health &amp; Build Versions
          </h1>
          <p className="mt-1 text-sm text-slate-400">
            Live linker build info (Major.Minor.Rel.Build.Hash), runtime status and version alignment across services.
          </p>
          {report && (
            <p className="mt-1 font-mono text-xs text-slate-500">
              Checked {report.checkedAt} · auto refresh 30 s · server cache 5 s
            </p>
          )}
        </div>
        <button
          type="button"
          data-testid="system-health-refresh"
          disabled={isRefreshing}
          onClick={handleRefresh}
          className="rounded-lg border border-slate-700 bg-slate-800 px-3.5 py-2 text-sm font-medium text-slate-100 hover:bg-slate-700 disabled:cursor-not-allowed disabled:opacity-60"
        >
          {isRefreshing ? 'Refreshing…' : 'Refresh health'}
        </button>
      </header>

      {!online && (
        <div
          role="status"
          data-testid="system-health-offline"
          className="mb-4 rounded-lg border border-amber-500/40 bg-amber-500/10 px-4 py-3 text-sm text-amber-200"
        >
          Offline — live fleet probes resume automatically when network connectivity returns.
        </div>
      )}

      {isLoading && (
        <div
          data-testid="system-health-loading"
          aria-busy="true"
          className="grid grid-cols-1 gap-4 md:grid-cols-3"
        >
          {[0, 1, 2].map((idx) => (
            <div
              key={idx}
              className="h-28 animate-pulse rounded-xl border border-slate-800 bg-slate-900/70 p-4"
            >
              <span className="sr-only">Loading system health…</span>
            </div>
          ))}
        </div>
      )}

      {!isLoading && report && (
        <>
          {backendUnreachable && (
            <div
              role="alert"
              data-testid="system-health-unreachable"
              className="mb-6 rounded-lg border border-rose-500/40 bg-rose-500/10 px-4 py-3 text-sm text-rose-200"
            >
              <strong className="font-semibold">Backend unreachable</strong> — The fleet report could not be fetched; every service without a direct probe is shown as down until the API answers again.
            </div>
          )}

          <section
            data-testid="system-health-cards"
            className="mb-6 grid grid-cols-1 gap-4 md:grid-cols-3"
          >
            <div
              data-testid="health-card-ui"
              className="rounded-xl border border-slate-800 bg-slate-900 p-4"
            >
              <div className="flex items-center justify-between">
                <span className="text-xs font-medium uppercase tracking-wide text-slate-400">
                  Web UI Bundle
                </span>
                <span className="inline-flex items-center rounded-full border border-emerald-500/40 bg-emerald-500/15 px-3 py-1 text-xs font-semibold text-emerald-300">
                  UP
                </span>
              </div>
              <div className="mt-2 font-mono text-lg font-semibold text-white">
                {buildInfo.version}
              </div>
              <p className="mt-1 font-mono text-xs text-slate-400">
                Build #{buildInfo.build} · Commit {buildInfo.shortHash} · Built {buildInfo.buildDate}
              </p>
            </div>

            <div
              data-testid="health-card-fleet"
              className="rounded-xl border border-slate-800 bg-slate-900 p-4"
            >
              <div className="flex items-center justify-between">
                <span className="text-xs font-medium uppercase tracking-wide text-slate-400">
                  Backend Fleet Reference
                </span>
                <span
                  className={`inline-flex items-center rounded-full border px-3 py-1 text-xs font-semibold ${fleetBadge.className}`}
                >
                  {fleetBadge.label}
                </span>
              </div>
              <div className="mt-2 font-mono text-lg font-semibold text-white">
                {report.version}
              </div>
              <p
                data-testid="health-card-fleet-summary"
                className="mt-1 font-mono text-xs text-slate-400"
              >
                {report.upServices}/{report.totalServices} services up · {report.matchedServices}/{report.totalServices} version-aligned · Mode {report.mode}
              </p>
            </div>

            <div
              data-testid="health-card-corpus"
              className="rounded-xl border border-slate-800 bg-slate-900 p-4"
            >
              <div className="flex items-center justify-between">
                <span className="text-xs font-medium uppercase tracking-wide text-slate-400">
                  Computer Image, Plugins &amp; Schema
                </span>
                <span
                  className={`inline-flex items-center rounded-full border px-3 py-1 text-xs font-semibold ${corpusBadge.className}`}
                >
                  {corpusBadge.label}
                </span>
              </div>
              <div className="mt-2 font-mono text-lg font-semibold text-white">
                {corpusRow?.version ?? 'unreachable'}
              </div>
              <p className="mt-1 font-mono text-xs text-slate-400">
                Plugins bundle {pluginsRow?.shortHash ?? '—'} · Schema v{report.schemaVersion ?? '—'} · Built {corpusRow?.buildDate ?? '—'}
              </p>
            </div>
          </section>

          {driftedRows.length > 0 && (
            <section
              data-testid="system-health-drift-note"
              className="mb-6 rounded-lg border border-amber-500/40 bg-amber-500/10 px-4 py-3 text-xs text-amber-200"
            >
              {driftedRows.map((row) => (
                <p key={row.service}>
                  <span className="font-mono font-semibold">{row.service}</span> runs build #
                  {row.build ?? '0'} ({row.shortHash ?? 'dev'}); reference is #
                  {report.build ?? buildInfo.build} ({report.shortHash ?? buildInfo.shortHash}).
                  Alert hugo_fleet_version_match fires after 15 min outside an upgrade window.
                </p>
              ))}
            </section>
          )}

          <div className="overflow-x-auto rounded-xl border border-slate-800 bg-slate-900">
            <table
              data-testid="system-health-table"
              aria-label="Service health and versions"
              className="min-w-full border-collapse text-left"
            >
              <thead>
                <tr className="border-b border-slate-800 text-xs uppercase tracking-wide text-slate-400">
                  <th className="px-3 py-3">Service</th>
                  <th className="px-3 py-3">Program / Module</th>
                  <th className="px-3 py-3">Status</th>
                  <th className="px-3 py-3">Version (Maj.Min.Rel.Build.Hash)</th>
                  <th className="px-3 py-3">Build</th>
                  <th className="px-3 py-3">Commit Hash</th>
                  <th className="px-3 py-3">Build Date</th>
                  <th className="px-3 py-3">Runtime &amp; Uptime</th>
                  <th className="px-3 py-3">Parity</th>
                </tr>
              </thead>
              <tbody>
                {report.services.map((row) => (
                  <ServiceRow
                    key={row.service}
                    row={row}
                    testId={`health-row-${row.service}`}
                  />
                ))}
              </tbody>
              {report.runnerd.length > 0 && (
                <tbody data-testid="system-health-runnerd">
                  <tr className="border-b border-slate-800 bg-slate-950/60">
                    <td colSpan={9} className="px-3 py-2 text-xs font-medium text-slate-400">
                      Heartbeat agents · from last heartbeat (ok if &lt; 60 s)
                    </td>
                  </tr>
                  {report.runnerd.map((row) => (
                    <ServiceRow
                      key={row.service}
                      row={row}
                      testId={`health-row-runnerd-${row.service}`}
                    />
                  ))}
                </tbody>
              )}
            </table>
          </div>

          <p className="mt-4 font-mono text-xs text-slate-500">
            Hostnames and error messages are hidden for anonymous viewers when health.public_detail=false.
            Response headers: X-Hugo-Version: {buildInfo.version} · X-Hugo-Commit: {buildInfo.shortHash}
          </p>
        </>
      )}

      <VersionFooter buildInfo={buildInfo} client={client} />
    </main>
  );
}
