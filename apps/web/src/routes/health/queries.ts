import type { ApiClient, components } from '@hugo/api-client-ts';
import {
  FLEET_HEALTH_QUERY_KEY,
  UI_BUILD_INFO,
  WEB_HEALTH_QUERY_KEY,
  fetchWebHealth,
  isUnreachable,
  mergeWebHealthIntoReport,
  unreachableFleetReport,
  type UiBuildInfo,
} from '../../lib/buildinfo';

export type FleetReport = components['schemas']['FleetReport'];
export type ServiceHealth = components['schemas']['FleetServiceRow'];
export type HealthStatus = components['schemas']['HealthInfo'];

export {
  FLEET_HEALTH_QUERY_KEY,
  UI_BUILD_INFO,
  WEB_HEALTH_QUERY_KEY,
  fetchWebHealth,
  isUnreachable,
  mergeWebHealthIntoReport,
  type UiBuildInfo,
};

export interface FleetHealthFetchResult {
  report: FleetReport;
  apiVersionHeader: string | null;
  apiCommitHeader: string | null;
}

export class FleetHealthApiError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.name = 'FleetHealthApiError';
    this.status = status;
  }
}

export function extractHealthErrorMessage(error: unknown, status: number): string {
  if (error && typeof error === 'object') {
    const rec = error as Record<string, unknown>;
    if (typeof rec.detail === 'string' && rec.detail.trim() !== '') {
      return rec.detail;
    }
    if (typeof rec.title === 'string' && rec.title.trim() !== '') {
      return rec.title;
    }
  }
  if (status === 403) {
    return 'Access to fleet health detail was refused (HTTP 403).';
  }
  return `Failed to fetch fleet health report (HTTP ${status}).`;
}

function isGatewayOutageStatus(status: number): boolean {
  return status === 502 || status === 503 || status === 504;
}

function logFleetUnreachable(code: string): void {
  console.error(
    JSON.stringify({
      severity: 'ERROR',
      message: 'fleet.error',
      code,
      version: UI_BUILD_INFO.version,
      commit: UI_BUILD_INFO.shortHash,
    }),
  );
}

export async function fetchFleetHealthReport(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<FleetHealthFetchResult> {
  try {
    const { data, error, response } = await api.GET('/api/v1/healthz', {
      params: { query: { all: true } },
      signal,
    });

    if (isGatewayOutageStatus(response.status)) {
      const code = `FLEET_HTTP_${response.status}`;
      logFleetUnreachable(code);
      return {
        report: unreachableFleetReport(code),
        apiVersionHeader: null,
        apiCommitHeader: null,
      };
    }

    if (error || !response.ok || !data || !Array.isArray(data.services)) {
      throw new FleetHealthApiError(
        extractHealthErrorMessage(error, response.status),
        response.status,
      );
    }

    return {
      report: data,
      apiVersionHeader: response.headers.get('X-Hugo-Version'),
      apiCommitHeader: response.headers.get('X-Hugo-Commit'),
    };
  } catch (err) {
    if (err instanceof FleetHealthApiError || signal?.aborted) {
      throw err;
    }
    const code = 'FLEET_UNREACHABLE';
    logFleetUnreachable(code);
    return {
      report: unreachableFleetReport(code),
      apiVersionHeader: null,
      apiCommitHeader: null,
    };
  }
}

export function isServiceUp(status: string): boolean {
  const normalized = status.toLowerCase();
  return normalized === 'ok' || normalized === 'up' || normalized === 'ready';
}

export function formatServiceStatusLabel(status: string): string {
  const normalized = status.toLowerCase();
  if (normalized === 'ok' || normalized === 'up' || normalized === 'ready') {
    return 'UP';
  }
  if (normalized === 'down') {
    return 'DOWN';
  }
  return status.toUpperCase();
}
