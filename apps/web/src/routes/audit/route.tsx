import { useState, type FormEvent } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { useApiClient } from '../../app/api';
import { useOnlineStatus, usePermissions } from '../../app/auth';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import {
  EMPTY_AUDIT_FILTERS,
  auditQueryKey,
  exportAuditLog,
  fetchAuditEvents,
  hasActiveAuditFilters,
  triggerFileDownload,
  type AuditEvent,
  type AuditExportFormat,
  type AuditExportResult,
  type AuditFilterValues,
} from './queries';

export interface AuditRouteProps {
  /** Optional lifecycle override for deterministic state rendering tests. */
  forcedState?: ScreenLifecycleState;
  /** Optional download callback override for deterministic unit testing. */
  onDownload?: (result: AuditExportResult) => void;
}

function outcomeTone(outcome?: string): StatusTone {
  switch ((outcome ?? '').toLowerCase()) {
    case 'allow':
    case 'ok':
    case 'approved':
    case 'success':
      return 'ok';
    case 'deny':
    case 'denied':
    case 'block':
    case 'blocked':
    case 'error':
    case 'failed':
      return 'error';
    case 'ask':
    case 'pending':
    case 'warn':
      return 'warn';
    default:
      return 'info';
  }
}

function formatOutcomeLabel(outcome?: string): string {
  const trimmed = outcome?.trim();
  if (!trimmed) return 'Recorded';
  return trimmed.charAt(0).toUpperCase() + trimmed.slice(1);
}

function formatShortHash(hash?: string): string {
  if (!hash) return '—';
  return hash.length > 14 ? `${hash.slice(0, 12)}…` : hash;
}

function AuditEventsTable({ events }: { events: readonly AuditEvent[] }) {
  return (
    <div className="overflow-x-auto">
      <table
        data-testid="audit-events-table"
        aria-label="Audit events"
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
            <th className="px-3 py-2">Timestamp</th>
            <th className="px-3 py-2">Actor</th>
            <th className="px-3 py-2">Action</th>
            <th className="px-3 py-2">Kind</th>
            <th className="px-3 py-2">Target</th>
            <th className="px-3 py-2">Rule</th>
            <th className="px-3 py-2">Outcome</th>
            <th className="px-3 py-2">Chain Hash</th>
          </tr>
        </thead>
        <tbody>
          {events.map((ev, index) => (
            <tr
              key={ev.id ?? `${ev.at ?? 'row'}-${index}`}
              data-testid={`audit-row-${ev.id ?? index}`}
              className="border-b"
              style={{ borderColor: 'var(--hugo-fill-border)' }}
            >
              <td
                className="whitespace-nowrap px-3 py-2 font-mono text-xs"
                style={{ color: 'var(--hugo-ink-secondary)' }}
              >
                {ev.at ?? '—'}
              </td>
              <td className="px-3 py-2 font-mono text-xs">{ev.actor ?? '—'}</td>
              <td className="px-3 py-2 font-medium">{ev.action ?? '—'}</td>
              <td className="px-3 py-2 font-mono text-xs">{ev.kind ?? '—'}</td>
              <td className="px-3 py-2 font-mono text-xs">{ev.target ?? '—'}</td>
              <td className="px-3 py-2 font-mono text-xs">{ev.rule_id ?? '—'}</td>
              <td className="px-3 py-2">
                <StatusPill tone={outcomeTone(ev.outcome)} label={formatOutcomeLabel(ev.outcome)} />
              </td>
              <td
                className="px-3 py-2 font-mono text-xs"
                title={ev.hash ?? ''}
                style={{ color: 'var(--hugo-ink-secondary)' }}
              >
                {formatShortHash(ev.hash)}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/**
 * S20 — Activity and audit (`/audit`, `WEB-AUDIT`).
 *
 * Binds to `listAuditEvents` and `exportAuditEvents` via `@hugo/api-client-ts`.
 * Enforces Casbin `audit:read` capability gating from `getMyPermissions`, all 5
 * lifecycle states (`loading`, `empty`, `error`, `ready`, `offline`), and
 * visible text status labels on every status pill.
 */
export function AuditRoute({ forcedState, onDownload }: AuditRouteProps = {}) {
  const api = useApiClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canReadAudit = hasPermission('audit', 'read');

  const [draftFilters, setDraftFilters] = useState<AuditFilterValues>(EMPTY_AUDIT_FILTERS);
  const [appliedFilters, setAppliedFilters] = useState<AuditFilterValues>(EMPTY_AUDIT_FILTERS);
  const [cursor, setCursor] = useState<string | undefined>(undefined);
  const [exportFormat, setExportFormat] = useState<AuditExportFormat>('csv');
  const [exportNotice, setExportNotice] = useState<{
    tone: StatusTone;
    label: string;
    detail: string;
  } | null>(null);

  const queryEnabled = forcedState === undefined && permissionsLoaded && canReadAudit && online;

  const eventsQuery = useQuery({
    queryKey: auditQueryKey(appliedFilters, cursor),
    enabled: queryEnabled,
    queryFn: ({ signal }) => fetchAuditEvents(api, appliedFilters, cursor, signal),
  });

  const exportMutation = useMutation({
    mutationFn: async (format: AuditExportFormat) => {
      const result = await exportAuditLog(api, appliedFilters, format);
      if (onDownload) {
        onDownload(result);
      } else {
        triggerFileDownload(result);
      }
      return result;
    },
    onSuccess: (result) => {
      setExportNotice({
        tone: 'ok',
        label: 'Exported',
        detail: `Downloaded ${result.filename} (${result.rowCount} rows, ${result.format.toUpperCase()}).`,
      });
    },
    onError: (err) => {
      setExportNotice({
        tone: 'error',
        label: 'Export failed',
        detail: err instanceof Error ? err.message : 'Unable to export audit events.',
      });
    },
  });

  const handleApplyFilters = (event?: FormEvent) => {
    event?.preventDefault();
    setCursor(undefined);
    setAppliedFilters({ ...draftFilters });
  };

  const handleResetFilters = () => {
    setDraftFilters(EMPTY_AUDIT_FILTERS);
    setAppliedFilters(EMPTY_AUDIT_FILTERS);
    setCursor(undefined);
  };

  if (forcedState === undefined && permissionsLoaded && !canReadAudit) {
    return (
      <section data-testid="screen-audit" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view activity and audit logs (missing audit:read)."
          />
        </div>
      </section>
    );
  }

  const events = eventsQuery.data?.items ?? [];
  const nextCursor = eventsQuery.data?.nextCursor;

  const resolvedState: ScreenLifecycleState = (() => {
    if (forcedState !== undefined) return forcedState;
    if (!online) return 'offline';
    if (!permissionsLoaded || eventsQuery.isPending) return 'loading';
    if (eventsQuery.isError) return 'error';
    if (events.length === 0) return 'empty';
    return 'ready';
  })();

  const headerTone: StatusTone =
    resolvedState === 'ready'
      ? 'ok'
      : resolvedState === 'offline'
        ? 'warn'
        : resolvedState === 'error'
          ? 'error'
          : resolvedState === 'loading'
            ? 'info'
            : 'idle';

  const headerLabel =
    resolvedState === 'ready'
      ? `${events.length} event${events.length === 1 ? '' : 's'}`
      : resolvedState === 'offline'
        ? 'Offline'
        : resolvedState === 'error'
          ? 'Error'
          : resolvedState === 'loading'
            ? 'Loading'
            : 'Empty';

  return (
    <section data-testid="screen-audit" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Activity and audit</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Filter every action and policy decision across your tenant and export hash-chained audit logs.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill tone={headerTone} label={headerLabel} data-testid="audit-status-pill" />
          <label className="sr-only" htmlFor="audit-export-format">
            Export format
          </label>
          <select
            id="audit-export-format"
            data-testid="audit-export-format"
            value={exportFormat}
            onChange={(e) => setExportFormat(e.target.value as AuditExportFormat)}
            disabled={!online || exportMutation.isPending}
            className="hugo-focus-ring border px-2.5 py-2 text-xs"
            style={{
              backgroundColor: 'var(--hugo-fill-control)',
              borderColor: 'var(--hugo-fill-border-strong)',
              color: 'var(--hugo-ink-primary)',
              borderRadius: 'var(--hugo-radius-md)',
            }}
          >
            <option value="csv">CSV</option>
            <option value="json">JSON</option>
            <option value="ndjson">NDJSON</option>
          </select>
          <Button
            type="button"
            variant="default"
            data-testid="audit-export"
            disabled={!online || exportMutation.isPending}
            onClick={() => exportMutation.mutate(exportFormat)}
          >
            {exportMutation.isPending ? 'Exporting…' : `Export ${exportFormat.toUpperCase()}`}
          </Button>
        </div>
      </header>

      <Card>
        <CardHeader>
          <CardTitle>Filter audit trail</CardTitle>
          <CardDescription>
            Narrow by actor, action, capability kind, outcome, bot ULID, or UTC timestamp window.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form onSubmit={handleApplyFilters} className="grid grid-cols-1 gap-3 md:grid-cols-4">
            <div className="flex flex-col gap-1">
              <label
                htmlFor="audit-filter-actor"
                style={{
                  color: 'var(--hugo-ink-secondary)',
                  fontSize: 'var(--hugo-type-caption-size)',
                }}
              >
                Actor
              </label>
              <Input
                id="audit-filter-actor"
                placeholder="owner@acme.test or user:..."
                data-testid="audit-filter-actor"
                value={draftFilters.actor}
                onChange={(e) => setDraftFilters((prev) => ({ ...prev, actor: e.target.value }))}
              />
            </div>
            <div className="flex flex-col gap-1">
              <label
                htmlFor="audit-filter-action"
                style={{
                  color: 'var(--hugo-ink-secondary)',
                  fontSize: 'var(--hugo-type-caption-size)',
                }}
              >
                Action
              </label>
              <Input
                id="audit-filter-action"
                placeholder="tool.exec, auth.login..."
                data-testid="audit-filter-action"
                value={draftFilters.action}
                onChange={(e) => setDraftFilters((prev) => ({ ...prev, action: e.target.value }))}
              />
            </div>
            <div className="flex flex-col gap-1">
              <label
                htmlFor="audit-filter-kind"
                style={{
                  color: 'var(--hugo-ink-secondary)',
                  fontSize: 'var(--hugo-type-caption-size)',
                }}
              >
                Kind
              </label>
              <Input
                id="audit-filter-kind"
                placeholder="policy, auth, billing..."
                data-testid="audit-filter-kind"
                value={draftFilters.kind}
                onChange={(e) => setDraftFilters((prev) => ({ ...prev, kind: e.target.value }))}
              />
            </div>
            <div className="flex flex-col gap-1">
              <label
                htmlFor="audit-filter-outcome"
                style={{
                  color: 'var(--hugo-ink-secondary)',
                  fontSize: 'var(--hugo-type-caption-size)',
                }}
              >
                Outcome
              </label>
              <select
                id="audit-filter-outcome"
                data-testid="audit-filter-outcome"
                value={draftFilters.outcome}
                onChange={(e) =>
                  setDraftFilters((prev) => ({ ...prev, outcome: e.target.value }))
                }
                className="hugo-focus-ring border px-3 py-2 text-sm"
                style={{
                  backgroundColor: 'var(--hugo-fill-control)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                  borderRadius: 'var(--hugo-radius-md)',
                }}
              >
                <option value="">All outcomes</option>
                <option value="allow">Allow</option>
                <option value="deny">Deny</option>
                <option value="ask">Ask</option>
                <option value="ok">OK</option>
                <option value="error">Error</option>
              </select>
            </div>
            <div className="flex flex-col gap-1">
              <label
                htmlFor="audit-filter-bot"
                style={{
                  color: 'var(--hugo-ink-secondary)',
                  fontSize: 'var(--hugo-type-caption-size)',
                }}
              >
                Bot ID
              </label>
              <Input
                id="audit-filter-bot"
                placeholder="01J..."
                data-testid="audit-filter-bot"
                value={draftFilters.bot_id}
                onChange={(e) => setDraftFilters((prev) => ({ ...prev, bot_id: e.target.value }))}
              />
            </div>
            <div className="flex flex-col gap-1">
              <label
                htmlFor="audit-filter-since"
                style={{
                  color: 'var(--hugo-ink-secondary)',
                  fontSize: 'var(--hugo-type-caption-size)',
                }}
              >
                Since (RFC 3339)
              </label>
              <Input
                id="audit-filter-since"
                placeholder="2026-12-01T00:00:00Z"
                data-testid="audit-filter-since"
                value={draftFilters.since}
                onChange={(e) => setDraftFilters((prev) => ({ ...prev, since: e.target.value }))}
              />
            </div>
            <div className="flex flex-col gap-1">
              <label
                htmlFor="audit-filter-until"
                style={{
                  color: 'var(--hugo-ink-secondary)',
                  fontSize: 'var(--hugo-type-caption-size)',
                }}
              >
                Until (RFC 3339)
              </label>
              <Input
                id="audit-filter-until"
                placeholder="2026-12-31T23:59:59Z"
                data-testid="audit-filter-until"
                value={draftFilters.until}
                onChange={(e) => setDraftFilters((prev) => ({ ...prev, until: e.target.value }))}
              />
            </div>
            <div className="flex items-end gap-2">
              <Button
                type="submit"
                data-testid="audit-filter"
                disabled={!online || eventsQuery.isFetching}
              >
                {eventsQuery.isFetching ? 'Filtering…' : 'Apply filter'}
              </Button>
              {hasActiveAuditFilters(appliedFilters) && (
                <Button
                  type="button"
                  variant="ghost"
                  data-testid="audit-filter-reset"
                  onClick={handleResetFilters}
                >
                  Clear
                </Button>
              )}
            </div>
          </form>
        </CardContent>
      </Card>

      {exportNotice && (
        <Card data-testid="audit-export-notice" role="status">
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <StatusPill tone={exportNotice.tone} label={exportNotice.label} />
            <span>{exportNotice.detail}</span>
          </div>
        </Card>
      )}

      <ScreenState
        state={resolvedState}
        emptyTitle="No audit events match your filters"
        emptyDescription={
          hasActiveAuditFilters(appliedFilters)
            ? 'Adjust or clear active filters to inspect other tenant activity.'
            : 'Tenant actions and policy decisions will appear here as soon as activity occurs.'
        }
        errorMessage={
          eventsQuery.error instanceof Error
            ? eventsQuery.error.message
            : 'Unable to load audit events.'
        }
        onRetry={() => void eventsQuery.refetch()}
        retryTestId="audit-retry"
      >
        {resolvedState === 'offline' ? (
          <div className="pt-2">
            <Button
              type="button"
              size="sm"
              data-testid="audit-retry"
              onClick={() => void eventsQuery.refetch()}
            >
              Retry connection
            </Button>
          </div>
        ) : (
          <Card>
            <CardHeader>
              <CardTitle>Audit log entries</CardTitle>
              <CardDescription>
                Hash-chained records returned with Cache-Control: no-store.
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-3">
              <AuditEventsTable events={events} />
              {nextCursor && (
                <div className="flex justify-end">
                  <Button
                    type="button"
                    variant="default"
                    size="sm"
                    data-testid="audit-next-page"
                    onClick={() => setCursor(nextCursor)}
                  >
                    Next page
                  </Button>
                </div>
              )}
            </CardContent>
          </Card>
        )}
      </ScreenState>
    </section>
  );
}
