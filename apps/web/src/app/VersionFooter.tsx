import type { ApiClient, components } from '@hugo/api-client-ts';
import {
  AboutHugoDialog,
  VersionFooter,
  fetchFleetHealthFromApi as fetchFleetHealthFromClient,
  formatWebDiagnostics,
  resolveApiVersionInfo,
  resolveFleetParity,
  type AboutHugoDialogProps,
  type ApiVersionHeaders,
  type FleetParityStatus,
  type VersionFooterProps,
} from '../components/version-footer';

export type FleetReport = components['schemas']['FleetReport'];

export function fetchFleetHealthFromApi(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<FleetReport> {
  return fetchFleetHealthFromClient(api, signal) as Promise<FleetReport>;
}

export {
  AboutHugoDialog,
  VersionFooter,
  formatWebDiagnostics,
  resolveApiVersionInfo,
  resolveFleetParity,
  type AboutHugoDialogProps,
  type ApiVersionHeaders,
  type FleetParityStatus,
  type VersionFooterProps,
};
