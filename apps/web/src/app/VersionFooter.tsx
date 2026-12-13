import { useMemo } from 'react';
import type { ApiClient, components } from '@hugo/api-client-ts';
import type { FleetHealthClient } from '../lib/buildinfo';
import {
  AboutHugoDialog,
  VersionFooter as BaseVersionFooter,
  fetchFleetHealthFromApi as fetchFleetHealthFromClient,
  formatWebDiagnostics,
  resolveApiVersionInfo,
  resolveFleetParity,
  type AboutHugoDialogProps,
  type ApiVersionHeaders,
  type FleetParityStatus,
  type VersionFooterProps as BaseVersionFooterProps,
} from '../components/version-footer';
import { useOptionalApiClient } from './api';

export type FleetReport = components['schemas']['FleetReport'];

export interface VersionFooterProps extends Omit<BaseVersionFooterProps, 'client'> {
  /** Optional explicit typed client override; defaults to `useOptionalApiClient()` from context. */
  client?: ApiClient | FleetHealthClient | null;
}

function adaptFleetHealthClient(api: ApiClient | FleetHealthClient): FleetHealthClient {
  return {
    async GET(path, options) {
      const { data, response } = await api.GET(path, options);
      return { data, response };
    },
  };
}

export function fetchFleetHealthFromApi(
  api?: ApiClient | FleetHealthClient | null,
  signal?: AbortSignal,
): Promise<FleetReport> {
  return fetchFleetHealthFromClient(api ? adaptFleetHealthClient(api) : undefined, signal);
}

/**
 * Shell-connected VersionFooter wiring the typed `@hugo/api-client-ts` context
 * client into the shared `components/version-footer` implementation.
 */
export function VersionFooter({ client, ...rest }: VersionFooterProps) {
  const contextClient = useOptionalApiClient();
  const rawClient = (client ?? contextClient) ?? undefined;
  const resolvedClient = useMemo(
    () => (rawClient ? adaptFleetHealthClient(rawClient) : undefined),
    [rawClient],
  );
  return <BaseVersionFooter client={resolvedClient} {...rest} />;
}

export {
  AboutHugoDialog,
  formatWebDiagnostics,
  resolveApiVersionInfo,
  resolveFleetParity,
  type AboutHugoDialogProps,
  type ApiVersionHeaders,
  type FleetParityStatus,
};
