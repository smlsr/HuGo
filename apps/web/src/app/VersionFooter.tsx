import { useQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import type { ApiClient, components } from '@hugo/api-client-ts';
import {
  FLEET_CHECK_INTERVAL_MS,
  FLEET_HEALTH_QUERY_KEY,
  UI_BUILD_INFO,
  isUnreachable,
  unreachableFleetReport,
  type UiBuildInfo,
} from '../lib/buildinfo';
import { useOptionalApiClient } from './api';

type FleetReport = components['schemas']['FleetReport'];

/**
 * Fetches `/api/v1/healthz?all=true` through the typed `@hugo/api-client-ts`
 * client, returning a synthesized unreachable report on failure so callers
 * never crash on transient outages (VERSIONING.md §V2.3, §V8.7).
 */
export async function fetchFleetHealthFromApi(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<FleetReport> {
  let code: string;
  try {
    const { data, response } = await api.GET('/api/v1/healthz', {
      params: { query: { all: true } },
      signal,
    });
    if (response.status === 200 && data && Array.isArray(data.services)) {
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
  /** Optional explicit typed client override; defaults to `useApiClient()` from context. */
  client?: ApiClient;
  /** Polling interval in ms; defaults to `FLEET_CHECK_INTERVAL_MS` (5 min, VERSIONING.md §V8.8). */
  refetchIntervalMs?: number;
  /** Optional reload handler override for deterministic testing. */
  onReload?: () => void;
}

/**
 * Persistent shell footer per docs/spec/VERSIONING.md §V8.8 & §V2.3 (VER-032).
 *
 * - Renders `v{buildInfo.version}` with `data-testid="ui-version"` linking to `/health`.
 * - Compares the UI bundle version with the fleet reference every 5 minutes.
 * - Shows `data-testid="ui-version-update"` ("New version available — reload")
 *   only when the fleet is reachable and its reference version differs.
 * - Never mutates the `ui-version` text on drift.
 */
export function VersionFooter({
  buildInfo = UI_BUILD_INFO,
  client,
  refetchIntervalMs = FLEET_CHECK_INTERVAL_MS,
  onReload,
}: VersionFooterProps) {
  const contextClient = useOptionalApiClient();
  const api = client ?? contextClient;
  if (!api) {
    throw new Error('VersionFooter requires ApiClientProvider or an explicit client prop');
  }

  const { data: fleet } = useQuery({
    queryKey: FLEET_HEALTH_QUERY_KEY,
    queryFn: ({ signal }) => fetchFleetHealthFromApi(api, signal),
    refetchInterval: refetchIntervalMs,
    refetchIntervalInBackground: true,
    staleTime: 0,
  });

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
      <Link
        to="/health"
        data-testid="ui-version"
        className="hugo-focus-ring font-mono underline-offset-4 hover:underline"
        style={{ color: 'var(--hugo-ink-primary)' }}
      >
        v{buildInfo.version}
      </Link>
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
    </footer>
  );
}
