import { useEffect, useRef, useState, type FormEvent } from 'react';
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
  DialogContent,
  DialogRoot,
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
  exportPlatformAuditLog,
  fetchAuditEvents,
  fetchPlatformAuditEvents,
  hasActiveAuditFilters,
  triggerFileDownload,
  type AuditExportFormat,
  type AuditExportResult,
  type AuditFilterValues,
  type AuditScopeMode,
  type PlatformAuditSubScope,
  type UnifiedAuditRow,
} from './queries';

export interface AuditRouteProps {
  /** Optional lifecycle override for deterministic state rendering tests. */
  forcedState?: ScreenLifecycleState;
  /** Optional download callback override for deterministic unit testing. */
  onDownload?: (result: AuditExportResult) => void;
  /** Initial audit scope (`org` on `/audit`, `platform` on `/admin/platform/audit`). */
  initialScope?: AuditScopeMode;
}

const OVAL_INPUT_STYLE = {
  paddingLeft: '14px',
  paddingRight: '14px',
} as const;

const OVAL_SELECT_STYLE = {
  padding: '0 14px',
  minHeight: 'var(--hugo-control-height-md, 38px)',
  backgroundColor: 'var(--hugo-fill-control)',
  borderColor: 'var(--hugo-fill-border-strong)',
  color: 'var(--hugo-ink-primary)',
  borderRadius: 'var(--hugo-radius-md)',
} as const;

const PILL_PAD_STYLE = {
  padding: '3px 11px',
} as const;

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

const ULID_OR_UUID_RE =
  /^[0-9A-HJKMNP-TV-Z]{26}$|^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

function formatActorDisplay(rawActor: string): { label: string; rawId?: string } {
  const trimmed = rawActor.trim();
  if (!trimmed) return { label: 'System' };
  if (trimmed.startsWith('bot:')) {
    const rest = trimmed.slice(4);
    if (ULID_OR_UUID_RE.test(rest)) {
      return { label: 'Bot', rawId: trimmed };
    }
    return { label: rest, rawId: trimmed };
  }
  if (trimmed.startsWith('user:')) {
    const rest = trimmed.slice(5);
    if (ULID_OR_UUID_RE.test(rest)) {
      return { label: 'User', rawId: rest };
    }
    return { label: rest, rawId: trimmed };
  }
  if (ULID_OR_UUID_RE.test(trimmed)) {
    return { label: 'Account actor', rawId: trimmed };
  }
  return { label: trimmed };
}

function formatResourceDisplay(ev: UnifiedAuditRow): { label: string; rawId?: string } {
  const raw = (ev.resource_id ?? ev.target ?? '').trim();
  if (!raw) return { label: '—' };
  if (ULID_OR_UUID_RE.test(raw)) {
    const prefix = ev.resource_type?.trim() ? ev.resource_type.trim() : 'Resource';
    return { label: prefix, rawId: raw };
  }
  return { label: raw, rawId: ev.resource_id && ev.resource_id !== raw ? ev.resource_id : undefined };
}

/**
 * Displays a human-readable label with hover `ID: <rawId>` and click-to-toggle
 * raw ID reveal, automatically reverting to the display name on outside click or
 * second click (CR-032).
 */
function AuditIdRevealLabel({
  displayName,
  rawId,
  testId,
}: {
  displayName: string;
  rawId?: string;
  testId?: string;
}) {
  const [revealed, setRevealed] = useState(false);
  const buttonRef = useRef<HTMLButtonElement | null>(null);

  useEffect(() => {
    if (!revealed) return;
    const handleOutside = (event: MouseEvent) => {
      if (buttonRef.current && !buttonRef.current.contains(event.target as Node)) {
        setRevealed(false);
      }
    };
    document.addEventListener('mousedown', handleOutside);
    return () => document.removeEventListener('mousedown', handleOutside);
  }, [revealed]);

  if (!rawId || rawId === displayName) {
    return <span data-testid={testId}>{displayName}</span>;
  }

  return (
    <button
      ref={buttonRef}
      type="button"
      data-testid={testId}
      title={`ID: ${rawId}`}
      onClick={(event) => {
        event.stopPropagation();
        setRevealed((prev) => !prev);
      }}
      className="hugo-focus-ring cursor-pointer border-0 bg-transparent p-0 text-left font-inherit underline decoration-dotted underline-offset-2"
      style={{ color: 'inherit' }}
    >
      {revealed ? <span className="font-mono text-xs">{rawId}</span> : displayName}
    </button>
  );
}

function AuditEventsTable({
  events,
  showScopeColumn,
  onSelectEvent,
}: {
  events: readonly UnifiedAuditRow[];
  showScopeColumn: boolean;
  onSelectEvent: (ev: UnifiedAuditRow) => void;
}) {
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
            {showScopeColumn && <th className="px-3 py-2">Scope / Org</th>}
            <th className="px-3 py-2">Actor</th>
            <th className="px-3 py-2">Action</th>
            <th className="px-3 py-2">Resource</th>
            <th className="px-3 py-2">Outcome</th>
            <th className="px-3 py-2">Chain Hash</th>
            <th className="px-3 py-2 text-right">Details</th>
          </tr>
        </thead>
        <tbody>
          {events.map((ev, index) => {
            const actorInfo = formatActorDisplay(ev.actor);
            const resourceInfo = formatResourceDisplay(ev);
            const orgDisplayName = ev.account_name || ev.account_slug || (ev.scope === 'platform' ? 'Platform' : 'Workspace');

            return (
              <tr
                key={ev.id || `${ev.at}-${index}`}
                data-testid={`audit-row-${ev.id || index}`}
                onClick={() => onSelectEvent(ev)}
                className="cursor-pointer border-b transition-colors hover:bg-black/5 dark:hover:bg-white/5"
                style={{ borderColor: 'var(--hugo-fill-border)' }}
              >
                <td
                  className="whitespace-nowrap px-3 py-2 font-mono text-xs"
                  style={{ color: 'var(--hugo-ink-secondary)' }}
                >
                  {ev.at || '—'}
                </td>
                {showScopeColumn && (
                  <td className="px-3 py-2">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <StatusPill
                        tone={ev.scope === 'platform' ? 'info' : 'idle'}
                        label={ev.scope === 'platform' ? 'Platform' : 'Org'}
                        style={PILL_PAD_STYLE}
                      />
                      <span className="text-xs font-medium">
                        <AuditIdRevealLabel
                          displayName={orgDisplayName}
                          rawId={ev.account_id}
                          testId={`audit-org-label-${ev.id || index}`}
                        />
                      </span>
                    </div>
                  </td>
                )}
                <td className="px-3 py-2 text-xs font-medium">
                  <AuditIdRevealLabel
                    displayName={actorInfo.label}
                    rawId={actorInfo.rawId}
                    testId={`audit-actor-label-${ev.id || index}`}
                  />
                </td>
                <td className="px-3 py-2 font-medium">{ev.action || '—'}</td>
                <td className="px-3 py-2 text-xs">
                  <div className="flex flex-col gap-0.5">
                    {ev.resource_type && (
                      <span
                        className="font-mono text-[11px]"
                        style={{ color: 'var(--hugo-ink-secondary)' }}
                      >
                        {ev.resource_type}
                      </span>
                    )}
                    <AuditIdRevealLabel
                      displayName={resourceInfo.label}
                      rawId={resourceInfo.rawId}
                      testId={`audit-resource-label-${ev.id || index}`}
                    />
                  </div>
                </td>
                <td className="px-3 py-2">
                  <StatusPill
                    tone={outcomeTone(ev.outcome)}
                    label={formatOutcomeLabel(ev.outcome)}
                    style={PILL_PAD_STYLE}
                  />
                </td>
                <td
                  className="px-3 py-2 font-mono text-xs"
                  title={ev.hash ?? ''}
                  style={{ color: 'var(--hugo-ink-secondary)' }}
                >
                  {formatShortHash(ev.hash)}
                </td>
                <td className="px-3 py-2 text-right">
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    data-testid={`audit-inspect-${ev.id || index}`}
                    onClick={(event) => {
                      event.stopPropagation();
                      onSelectEvent(ev);
                    }}
                  >
                    Inspect
                  </Button>
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

/**
 * S20 — Activity and audit (`/audit`, `WEB-AUDIT`) and
 * S53 — Platform / System Audit Logs (`/admin/platform/audit`, `CR-030`).
 *
 * Binds to `listAuditEvents` / `exportAuditEvents` (Team/Org scope) and
 * `listPlatformAuditEvents` / `exportPlatformAuditEvents` (Platform scope) via
 * `@hugo/api-client-ts`. Enforces Casbin capability gating, all 5 UI lifecycle
 * states, event detail drawer inspection, CSV/JSON/NDJSON export, display-name
 * ID reveal, and generous horizontal padding on oval controls and pills.
 */
export function AuditRoute({
  forcedState,
  onDownload,
  initialScope = 'org',
}: AuditRouteProps = {}) {
  const api = useApiClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canReadOrgAudit = hasPermission('audit', 'read');
  const canReadPlatformAudit = hasPermission('platform_audit', 'read');

  const resolvedInitialScope: AuditScopeMode =
    initialScope === 'platform'
      ? 'platform'
      : canReadOrgAudit
        ? 'org'
        : canReadPlatformAudit
          ? 'platform'
          : 'org';

  const [scope, setScope] = useState<AuditScopeMode>(resolvedInitialScope);
  const [draftFilters, setDraftFilters] = useState<AuditFilterValues>(EMPTY_AUDIT_FILTERS);
  const [appliedFilters, setAppliedFilters] = useState<AuditFilterValues>(EMPTY_AUDIT_FILTERS);
  const [cursor, setCursor] = useState<string | undefined>(undefined);
  const [exportFormat, setExportFormat] = useState<AuditExportFormat>('csv');
  const [selectedEvent, setSelectedEvent] = useState<UnifiedAuditRow | null>(null);
  const [exportNotice, setExportNotice] = useState<{
    tone: StatusTone;
    label: string;
    detail: string;
  } | null>(null);

  useEffect(() => {
    if (initialScope === 'platform') {
      setScope('platform');
    } else if (canReadOrgAudit) {
      setScope('org');
    } else if (canReadPlatformAudit) {
      setScope('platform');
    } else {
      setScope('org');
    }
  }, [initialScope, canReadOrgAudit, canReadPlatformAudit]);

  const activeScopePermitted =
    scope === 'platform' ? canReadPlatformAudit : canReadOrgAudit;

  const rootTestId =
    initialScope === 'platform' ? 'screen-platform-audit' : 'screen-audit';

  const queryEnabled =
    forcedState === undefined && permissionsLoaded && activeScopePermitted && online;

  const eventsQuery = useQuery({
    queryKey: auditQueryKey(scope, appliedFilters, cursor),
    enabled: queryEnabled,
    queryFn: ({ signal }) =>
      scope === 'platform'
        ? fetchPlatformAuditEvents(api, appliedFilters, cursor, signal)
        : fetchAuditEvents(api, appliedFilters, cursor, signal),
  });

  const exportMutation = useMutation({
    mutationFn: async (format: AuditExportFormat) => {
      const result =
        scope === 'platform'
          ? await exportPlatformAuditLog(api, appliedFilters, format)
          : await exportAuditLog(api, appliedFilters, format);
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

  const handleScopeSwitch = (nextScope: AuditScopeMode) => {
    if (nextScope === scope) return;
    setScope(nextScope);
    setCursor(undefined);
    setSelectedEvent(null);
    setExportNotice(null);
  };

  if (forcedState === undefined && permissionsLoaded && !activeScopePermitted) {
    return (
      <section data-testid={rootTestId} className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage={
              scope === 'platform'
                ? 'You do not have permission to view Platform / System audit logs (missing platform_audit:read).'
                : 'You do not have permission to view activity and audit logs (missing audit:read).'
            }
          />
        </div>
      </section>
    );
  }

  const events = eventsQuery.data?.items ?? [];
  const nextCursor = eventsQuery.data?.nextCursor;
  const chainValid = eventsQuery.data?.chainValid;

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
    <section data-testid={rootTestId} className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">
            {scope === 'platform' ? 'Platform & System Audit Logs' : 'Activity and audit'}
          </h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            {scope === 'platform'
              ? 'Inspect immutable hash-chained audit events across platform control-plane actions and tenant organizations.'
              : 'Filter every action, sign-in, org change, and policy decision across your organization and export hash-chained logs.'}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            tone={headerTone}
            label={headerLabel}
            data-testid="audit-status-pill"
            style={PILL_PAD_STYLE}
          />
          {chainValid !== undefined && (
            <StatusPill
              tone={chainValid ? 'ok' : 'error'}
              label={chainValid ? 'Hash chain verified' : 'Hash chain warning'}
              data-testid="audit-chain-pill"
              style={PILL_PAD_STYLE}
            />
          )}
          <label className="sr-only" htmlFor="audit-export-format">
            Export format
          </label>
          <select
            id="audit-export-format"
            data-testid="audit-export-format"
            value={exportFormat}
            onChange={(e) => setExportFormat(e.target.value as AuditExportFormat)}
            disabled={!online || exportMutation.isPending}
            className="hugo-focus-ring border text-xs"
            style={OVAL_SELECT_STYLE}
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
          <Button
            type="button"
            variant="outline"
            data-testid="audit-export-json"
            disabled={!online || exportMutation.isPending}
            onClick={() => exportMutation.mutate('json')}
          >
            JSON
          </Button>
        </div>
      </header>

      {canReadPlatformAudit && (
        <div
          role="tablist"
          aria-label="Audit scope"
          className="flex flex-wrap items-center gap-2"
        >
          {canReadOrgAudit && (
            <Button
              type="button"
              role="tab"
              aria-selected={scope === 'org'}
              variant={scope === 'org' ? 'primary' : 'outline'}
              size="sm"
              data-testid="audit-scope-org"
              onClick={() => handleScopeSwitch('org')}
            >
              Team / Org Audit Logs
            </Button>
          )}
          <Button
            type="button"
            role="tab"
            aria-selected={scope === 'platform'}
            variant={scope === 'platform' ? 'primary' : 'outline'}
            size="sm"
            data-testid="audit-scope-platform"
            onClick={() => handleScopeSwitch('platform')}
          >
            Platform / System Audit Logs
          </Button>
          {scope === 'platform' && (
            <select
              aria-label="Platform audit source"
              data-testid="audit-platform-subscope"
              value={draftFilters.platform_scope}
              onChange={(e) => {
                const nextSub = e.target.value as PlatformAuditSubScope;
                setDraftFilters((prev) => ({ ...prev, platform_scope: nextSub }));
                setAppliedFilters((prev) => ({ ...prev, platform_scope: nextSub }));
                setCursor(undefined);
              }}
              className="hugo-focus-ring border text-xs"
              style={OVAL_SELECT_STYLE}
            >
              <option value="all">All (Platform + Orgs)</option>
              <option value="platform">Platform Control Plane Only</option>
              <option value="org">Organizations Only</option>
            </select>
          )}
        </div>
      )}

      <Card>
        <CardHeader>
          <CardTitle>Filter audit trail</CardTitle>
          <CardDescription>
            Search across actor, action, resource type, outcome, or UTC timestamp window. Click any row to open the full event inspector.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form onSubmit={handleApplyFilters} className="grid grid-cols-1 gap-3 md:grid-cols-4">
            <div className="flex flex-col gap-1 md:col-span-2">
              <label
                htmlFor="audit-filter-search"
                style={{
                  color: 'var(--hugo-ink-secondary)',
                  fontSize: 'var(--hugo-type-caption-size)',
                }}
              >
                Search
              </label>
              <Input
                id="audit-filter-search"
                placeholder="Search actor, action, target, reason…"
                data-testid="audit-filter-search"
                style={OVAL_INPUT_STYLE}
                value={draftFilters.q}
                onChange={(e) => setDraftFilters((prev) => ({ ...prev, q: e.target.value }))}
              />
            </div>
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
                placeholder="owner@acme.test or bot:atlas"
                data-testid="audit-filter-actor"
                style={OVAL_INPUT_STYLE}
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
                placeholder="auth.password.login, platform.org…"
                data-testid="audit-filter-action"
                style={OVAL_INPUT_STYLE}
                value={draftFilters.action}
                onChange={(e) => setDraftFilters((prev) => ({ ...prev, action: e.target.value }))}
              />
            </div>
            <div className="flex flex-col gap-1">
              <label
                htmlFor="audit-filter-resource-type"
                style={{
                  color: 'var(--hugo-ink-secondary)',
                  fontSize: 'var(--hugo-type-caption-size)',
                }}
              >
                Resource type
              </label>
              <Input
                id="audit-filter-resource-type"
                placeholder="org, user, auth, policy, secret…"
                data-testid="audit-filter-resource-type"
                style={OVAL_INPUT_STYLE}
                value={draftFilters.resource_type}
                onChange={(e) =>
                  setDraftFilters((prev) => ({ ...prev, resource_type: e.target.value }))
                }
              />
            </div>
            {scope === 'org' ? (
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
                  placeholder="policy, auth, billing…"
                  data-testid="audit-filter-kind"
                  style={OVAL_INPUT_STYLE}
                  value={draftFilters.kind}
                  onChange={(e) => setDraftFilters((prev) => ({ ...prev, kind: e.target.value }))}
                />
              </div>
            ) : (
              <div className="flex flex-col gap-1">
                <label
                  htmlFor="audit-filter-account"
                  style={{
                    color: 'var(--hugo-ink-secondary)',
                    fontSize: 'var(--hugo-type-caption-size)',
                  }}
                >
                  Organization / Account
                </label>
                <Input
                  id="audit-filter-account"
                  placeholder="acme or account ID"
                  data-testid="audit-filter-account"
                  style={OVAL_INPUT_STYLE}
                  value={draftFilters.account_id}
                  onChange={(e) =>
                    setDraftFilters((prev) => ({ ...prev, account_id: e.target.value }))
                  }
                />
              </div>
            )}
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
                className="hugo-focus-ring border text-sm"
                style={OVAL_SELECT_STYLE}
              >
                <option value="">All outcomes</option>
                <option value="allow">Allow</option>
                <option value="deny">Deny</option>
                <option value="ask">Ask</option>
                <option value="ok">OK</option>
                <option value="approved">Approved</option>
                <option value="error">Error</option>
              </select>
            </div>
            {scope === 'org' && (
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
                  style={OVAL_INPUT_STYLE}
                  value={draftFilters.bot_id}
                  onChange={(e) => setDraftFilters((prev) => ({ ...prev, bot_id: e.target.value }))}
                />
              </div>
            )}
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
                style={OVAL_INPUT_STYLE}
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
                style={OVAL_INPUT_STYLE}
                value={draftFilters.until}
                onChange={(e) => setDraftFilters((prev) => ({ ...prev, until: e.target.value }))}
              />
            </div>
            <div className="flex items-end gap-2 md:col-span-2">
              <Button
                type="submit"
                data-testid="audit-filter"
                disabled={!online || eventsQuery.isFetching}
              >
                {eventsQuery.isFetching ? 'Filtering…' : 'Apply filter'}
              </Button>
              {hasActiveAuditFilters(appliedFilters, scope) && (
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
            <StatusPill
              tone={exportNotice.tone}
              label={exportNotice.label}
              style={PILL_PAD_STYLE}
            />
            <span>{exportNotice.detail}</span>
          </div>
        </Card>
      )}

      <ScreenState
        state={resolvedState}
        emptyTitle="No audit events match your filters"
        emptyDescription={
          hasActiveAuditFilters(appliedFilters, scope)
            ? 'Adjust or clear active filters to inspect other activity.'
            : 'Sign-ins, organization changes, and policy decisions will appear here as soon as activity occurs.'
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
              <CardTitle>
                {scope === 'platform' ? 'Platform & cross-org audit log entries' : 'Audit log entries'}
              </CardTitle>
              <CardDescription>
                Immutable SHA-256 hash-chained records returned with Cache-Control: no-store.
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-3">
              <AuditEventsTable
                events={events}
                showScopeColumn={scope === 'platform'}
                onSelectEvent={setSelectedEvent}
              />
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

      <DialogRoot
        open={selectedEvent !== null}
        onOpenChange={(open) => {
          if (!open) setSelectedEvent(null);
        }}
      >
        <DialogContent
          title={selectedEvent ? `Audit event · ${selectedEvent.action}` : 'Audit event details'}
          description={selectedEvent?.at}
          data-testid="audit-detail-drawer"
        >
          {selectedEvent && (
            <div className="mt-3 space-y-3 text-sm">
              <div className="flex flex-wrap items-center gap-2">
                <StatusPill
                  tone={outcomeTone(selectedEvent.outcome)}
                  label={formatOutcomeLabel(selectedEvent.outcome)}
                  style={PILL_PAD_STYLE}
                />
                <StatusPill
                  tone={selectedEvent.scope === 'platform' ? 'info' : 'idle'}
                  label={selectedEvent.scope === 'platform' ? 'Platform scope' : 'Organization scope'}
                  style={PILL_PAD_STYLE}
                />
              </div>

              <dl className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                <div>
                  <dt className="text-xs font-medium" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Event ID
                  </dt>
                  <dd className="m-0 break-all font-mono text-xs">{selectedEvent.id}</dd>
                </div>
                <div>
                  <dt className="text-xs font-medium" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Timestamp (UTC)
                  </dt>
                  <dd className="m-0 font-mono text-xs">{selectedEvent.at || '—'}</dd>
                </div>
                <div>
                  <dt className="text-xs font-medium" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Actor
                  </dt>
                  <dd className="m-0 break-all text-xs font-medium">{selectedEvent.actor || '—'}</dd>
                </div>
                <div>
                  <dt className="text-xs font-medium" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Organization / Account
                  </dt>
                  <dd className="m-0 text-xs">
                    {selectedEvent.account_name || selectedEvent.account_slug || selectedEvent.account_id || 'Platform'}
                  </dd>
                </div>
                <div>
                  <dt className="text-xs font-medium" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Resource Type
                  </dt>
                  <dd className="m-0 font-mono text-xs">
                    {selectedEvent.resource_type || selectedEvent.kind || '—'}
                  </dd>
                </div>
                <div>
                  <dt className="text-xs font-medium" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Resource / Target
                  </dt>
                  <dd className="m-0 break-all font-mono text-xs">
                    {selectedEvent.resource_id || selectedEvent.target || '—'}
                  </dd>
                </div>
                {selectedEvent.request_id && (
                  <div>
                    <dt className="text-xs font-medium" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Request / Trace ID
                    </dt>
                    <dd className="m-0 break-all font-mono text-xs">{selectedEvent.request_id}</dd>
                  </div>
                )}
                {selectedEvent.ip_address && (
                  <div>
                    <dt className="text-xs font-medium" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      IP Address
                    </dt>
                    <dd className="m-0 font-mono text-xs">{selectedEvent.ip_address}</dd>
                  </div>
                )}
                {selectedEvent.rule_id && (
                  <div>
                    <dt className="text-xs font-medium" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Policy Rule
                    </dt>
                    <dd className="m-0 font-mono text-xs">{selectedEvent.rule_id}</dd>
                  </div>
                )}
                {selectedEvent.reason && (
                  <div className="sm:col-span-2">
                    <dt className="text-xs font-medium" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Reason
                    </dt>
                    <dd className="m-0 text-xs">{selectedEvent.reason}</dd>
                  </div>
                )}
              </dl>

              <div className="space-y-1">
                <div className="text-xs font-medium" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Cryptographic Hash Chain
                </div>
                <div
                  className="break-all rounded border p-2 font-mono text-[11px]"
                  style={{
                    borderColor: 'var(--hugo-fill-border)',
                    backgroundColor: 'var(--hugo-fill-subtle)',
                  }}
                >
                  <div>prev: {selectedEvent.hash_prev || '—'}</div>
                  <div>hash: {selectedEvent.hash || '—'}</div>
                </div>
              </div>

              {selectedEvent.metadata && Object.keys(selectedEvent.metadata).length > 0 && (
                <div className="space-y-1">
                  <div className="text-xs font-medium" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Metadata
                  </div>
                  <pre
                    data-testid="audit-detail-metadata"
                    className="m-0 max-h-48 overflow-auto rounded border p-2 font-mono text-xs"
                    style={{
                      borderColor: 'var(--hugo-fill-border)',
                      backgroundColor: 'var(--hugo-fill-subtle)',
                    }}
                  >
                    {JSON.stringify(selectedEvent.metadata, null, 2)}
                  </pre>
                </div>
              )}

              <div className="flex justify-end pt-2">
                <Button
                  type="button"
                  variant="outline"
                  data-testid="audit-detail-close"
                  onClick={() => setSelectedEvent(null)}
                >
                  Close
                </Button>
              </div>
            </div>
          )}
        </DialogContent>
      </DialogRoot>
    </section>
  );
}
