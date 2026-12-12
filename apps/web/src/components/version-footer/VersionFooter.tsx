import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import type { ApiClient } from '@hugo/api-client-ts';
import {
  FLEET_CHECK_INTERVAL_MS,
  FLEET_HEALTH_QUERY_KEY,
  UI_BUILD_INFO,
  fetchFleetHealth,
  isUnreachable,
  unreachableFleetReport,
  type FleetHealthClient,
  type FleetReport,
  type UiBuildInfo,
} from '../../lib/buildinfo';
import { useOptionalApiClient } from '../../app/api';
import {
  AboutHugoDialog,
  type ApiVersionHeaders,
} from './AboutHugoDialog';

const reportHeadersMap = new WeakMap<FleetReport, ApiVersionHeaders>();

/**
 * Fetches `/api/v1/healthz?all=true` through the typed `@hugo/api-client-ts`
 * client (or structural `FleetHealthClient`), recording `X-Hugo-Version` and
 * `X-Hugo-Commit` response headers without altering the cached `FleetReport`
 * shape shared with `/health`.
 */
export async function fetchFleetHealthFromApi(
  api: ApiClient | FleetHealthClient,
  signal?: AbortSignal,
): Promise<FleetReport> {
  let code: string;
  try {
    const { data, response } = await (api as FleetHealthClient).GET('/api/v1/healthz', {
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
  /** Optional explicit typed client override; defaults to `useOptionalApiClient()` or default fetch. */
  client?: ApiClient | FleetHealthClient;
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
 * - Renders `data-testid="app-version-footer"` on every route.
 * - Renders `v{buildInfo.version}` with `data-testid="ui-version"` linking to `/health`.
 * - Renders `data-testid="about-dialog-open"` opening the `About HuGo` dialog (`about-dialog`).
 * - Compares the UI bundle version with the fleet reference every 5 minutes and shows
 *   `data-testid="ui-version-update"` ("New version available — reload") only when reachable
 *   and drifted, never mutating `ui-version`.
 */
export function VersionFooter({
  buildInfo = UI_BUILD_INFO,
  client,
  refetchIntervalMs = FLEET_CHECK_INTERVAL_MS,
  onReload,
  onCopy,
}: VersionFooterProps) {
  const [aboutOpen, setAboutOpen] = useState(false);
  const contextClient = useOptionalApiClient();
  const api = client ?? contextClient;

  const { data: fleet } = useQuery({
    queryKey: FLEET_HEALTH_QUERY_KEY,
    queryFn: ({ signal }) =>
      api ? fetchFleetHealthFromApi(api, signal) : fetchFleetHealth(signal),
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
        borderColor: 'var(--hugo-fill-border)',
        backgroundColor: 'var(--hugo-surface-panel)',
        color: 'var(--hugo-ink-secondary)',
      }}
    >
      <div className="flex flex-wrap items-center gap-3">
        <Link
          to="/health"
          data-testid="ui-version"
          className="hugo-focus-ring font-mono underline-offset-4 hover:underline"
          style={{ color: 'var(--hugo-ink-primary)' }}
        >
          v{buildInfo.version}
        </Link>
        <button
          type="button"
          data-testid="about-dialog-open"
          onClick={() => setAboutOpen(true)}
          className="hugo-focus-ring hugo-transition cursor-pointer border px-2 py-0.5 text-xs font-medium"
          style={{
            borderColor: 'var(--hugo-fill-border)',
            backgroundColor: 'transparent',
            color: 'var(--hugo-ink-secondary)',
            borderRadius: 'var(--hugo-radius-sm)',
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
          className="hugo-focus-ring hugo-transition cursor-pointer border px-2.5 py-1 font-medium"
          style={{
            borderColor: 'var(--hugo-status-warn)',
            backgroundColor: 'var(--hugo-status-warn-surface)',
            color: 'var(--hugo-status-warn)',
            borderRadius: 'var(--hugo-radius-sm)',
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
