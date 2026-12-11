import { useQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import {
  FLEET_CHECK_INTERVAL_MS,
  FLEET_HEALTH_QUERY_KEY,
  UI_BUILD_INFO,
  fetchFleetHealth,
  isUnreachable,
  type FleetHealthClient,
  type UiBuildInfo,
} from '../lib/buildinfo';

export interface VersionFooterProps {
  buildInfo?: UiBuildInfo;
  client?: FleetHealthClient;
}

export function VersionFooter({
  buildInfo = UI_BUILD_INFO,
  client,
}: VersionFooterProps) {
  const { data: fleet } = useQuery({
    queryKey: FLEET_HEALTH_QUERY_KEY,
    queryFn: ({ signal }) => fetchFleetHealth(signal, client),
    refetchInterval: FLEET_CHECK_INTERVAL_MS,
    refetchIntervalInBackground: true,
    staleTime: 0,
  });

  const drifted =
    fleet !== undefined &&
    !isUnreachable(fleet) &&
    fleet.version !== buildInfo.version;

  return (
    <footer className="mt-8 flex flex-wrap items-center justify-between gap-3 border-t border-slate-800 pt-4 text-xs text-slate-400">
      <span data-testid="ui-version">
        <Link to="/health" className="font-mono text-slate-300 hover:text-white underline-offset-4 hover:underline">
          v{buildInfo.version}
        </Link>
      </span>
      {drifted && (
        <span data-testid="ui-version-update">
          <button
            type="button"
            onClick={() => window.location.reload()}
            className="rounded border border-amber-500/50 bg-amber-500/10 px-2.5 py-1 font-medium text-amber-200 hover:bg-amber-500/20"
          >
            New version available — reload
          </button>
        </span>
      )}
    </footer>
  );
}
