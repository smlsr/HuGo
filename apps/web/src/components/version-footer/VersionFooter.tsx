import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import {
  FLEET_CHECK_INTERVAL_MS,
  FLEET_HEALTH_QUERY_KEY,
  UI_BUILD_INFO,
  isUnreachable,
  unreachableFleetReport,
  type FleetHealthClient,
  type FleetReport,
  type UiBuildInfo,
} from '../../lib/buildinfo';
import {
  AboutHugoDialog,
  type ApiVersionHeaders,
} from './AboutHugoDialog';

const reportHeadersMap = new WeakMap<FleetReport, ApiVersionHeaders>();

function createDefaultFleetClient(): FleetHealthClient {
  return {
    async GET(path, options) {
      const qs = options.params.query.all ? '?all=true' : '';
      const response = await fetch(`${path}${qs}`, {
        method: 'GET',
        headers: { Accept: 'application/json' },
        signal: options.signal,
      });
      let data: FleetReport | undefined;
      if (response.status === 200) {
        try {
          data = (await response.json()) as FleetReport;
        } catch {
          data = undefined;
        }
      }
      return { data, response };
    },
  };
}

/**
 * Fetches `/api/v1/healthz?all=true` through any `FleetHealthClient` (including
 * the typed `@hugo/api-client-ts` client), recording `X-Hugo-Version` and
 * `X-Hugo-Commit` response headers without altering the cached `FleetReport`
 * shape shared with `/health`.
 */
export async function fetchFleetHealthFromApi(
  api?: FleetHealthClient | null,
  signal?: AbortSignal,
): Promise<FleetReport> {
  const effectiveApi = api ?? createDefaultFleetClient();
  let code: string;
  try {
    const { data, response } = await effectiveApi.GET('/api/v1/healthz', {
      params: { query: { all: true } },
      signal,
    });
    if (response.status === 200 && data && Array.isArray(data.services)) {
      reportHeadersMap.set(data, {
        version: response.headers.get('X-Hugo-Version'),
        commit: response.headers.get('X-Hugo-Commit'),
      });
      return data;
    }
    code = response.status === 200 ? 'FLEET_INVALID_REPORT' : `FLEET_HTTP_${response.status}`;
  } catch (err) {
    if (signal?.aborted) {
      throw err;
    }
    code = 'FLEET_UNREACHABLE';
  }
  console.error(
    JSON.stringify({
      severity: 'ERROR',
      message: 'fleet.error',
      code,
      version: UI_BUILD_INFO.version,
      commit: UI_BUILD_INFO.shortHash,
    }),
  );
  return unreachableFleetReport(code);
}

export interface VersionFooterProps {
  buildInfo?: UiBuildInfo;
  /** Optional explicit client override; defaults to direct `fetch('/api/v1/healthz?all=true')`. */
  client?: FleetHealthClient | null;
  /** Polling interval in ms; defaults to `FLEET_CHECK_INTERVAL_MS` (5 min, VERSIONING.md §V8.8). */
  refetchIntervalMs?: number;
  /** Optional reload handler override for deterministic testing. */
  onReload?: () => void;
  /** Optional clipboard copy override for deterministic testing. */
  onCopy?: (text: string) => Promise<void> | void;
}

/**
 * Persistent shell footer per docs/spec/VERSIONING.md §V8.8 & §V12 (`CAP-UI-VERSION-FOOTER`).
 *
 * Self-contained with zero workspace package imports (`@hugo/tokens`, `@hugo/api-client-ts`)
 * so `deploy/docker/web.Dockerfile` builds cleanly without copying `packages/*`.
 */
export function VersionFooter({
  buildInfo = UI_BUILD_INFO,
  client,
  refetchIntervalMs = FLEET_CHECK_INTERVAL_MS,
  onReload,
  onCopy,
}: VersionFooterProps) {
  const [aboutOpen, setAboutOpen] = useState(false);
  const effectiveClient = client ?? undefined;

  const { data: fleet } = useQuery({
    queryKey: FLEET_HEALTH_QUERY_KEY,
    queryFn: ({ signal }) => fetchFleetHealthFromApi(effectiveClient, signal),
    refetchInterval: refetchIntervalMs,
    refetchIntervalInBackground: true,
    staleTime: 0,
  });

  const apiHeaders = fleet ? reportHeadersMap.get(fleet) : undefined;
  const fleetVersion = fleet?.version?.trim() ?? '';
  const drifted =
    fleet !== undefined &&
    !isUnreachable(fleet) &&
    fleetVersion !== '' &&
    fleetVersion !== buildInfo.version;

  const handleReload = () => {
    if (onReload) {
      onReload();
      return;
    }
    window.location.reload();
  };

  return (
    <footer
      data-testid="app-version-footer"
      className="mt-auto flex flex-wrap items-center justify-between gap-3 border-t px-4 py-3 text-xs"
      style={{
        borderColor: 'var(--hugo-fill-border, #1e293b)',
        backgroundColor: 'var(--hugo-surface-sidebar, var(--hugo-surface-card))',
        color: 'var(--hugo-ink-secondary, #94a3b8)',
      }}
    >
      <div className="flex flex-wrap items-center gap-3">
        <Link
          to="/health"
          data-testid="ui-version"
          className="hugo-focus-ring font-mono underline-offset-4 hover:underline"
          style={{ color: 'var(--hugo-ink-primary, #f8fafc)' }}
        >
          v{buildInfo.version}
        </Link>
        <button
          type="button"
          data-testid="about-dialog-open"
          onClick={() => setAboutOpen(true)}
          className="hugo-focus-ring hugo-transition cursor-pointer border px-3 py-1 text-xs font-medium"
          style={{
            borderColor: 'var(--hugo-fill-border, #334155)',
            backgroundColor: 'transparent',
            color: 'var(--hugo-ink-secondary, #94a3b8)',
            borderRadius: 'var(--hugo-radius-sm, 4px)',
            paddingInline: '14px',
            paddingBlock: '4px',
          }}
        >
          About
        </button>
      </div>

      {drifted && (
        <button
          type="button"
          data-testid="ui-version-update"
          onClick={handleReload}
          className="hugo-focus-ring hugo-transition cursor-pointer border px-3.5 py-1 font-medium"
          style={{
            borderColor: 'var(--hugo-status-warn, #f59e0b)',
            backgroundColor: 'var(--hugo-status-warn-surface, rgba(245, 158, 11, 0.15))',
            color: 'var(--hugo-status-warn, #fcd34d)',
            borderRadius: 'var(--hugo-radius-sm, 4px)',
            paddingInline: '14px',
            paddingBlock: '4px',
          }}
        >
          New version available — reload
        </button>
      )}

      <AboutHugoDialog
        open={aboutOpen}
        onOpenChange={setAboutOpen}
        buildInfo={buildInfo}
        fleet={fleet}
        apiHeaders={apiHeaders}
        onCopy={onCopy}
      />
    </footer>
  );
}
