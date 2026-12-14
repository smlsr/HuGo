import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { ApiClient, components } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';

export type Device = components['schemas']['Device'];
export type DeviceDetailsResponse = components['schemas']['DeviceDetailsResponse'];
export type DeviceTaskSummary = components['schemas']['DeviceTaskSummary'];
export type DeviceDailyMetricPoint = components['schemas']['DeviceDailyMetricPoint'];
export type DeviceHistoryEvent = components['schemas']['DeviceHistoryEvent'];
export type DeviceLinkApproveRequest = components['schemas']['DeviceLinkApproveRequest'];
export type DeviceLinkApproveResponse = components['schemas']['DeviceLinkApproveResponse'];
export type ReauthRequest = components['schemas']['ReauthRequest'];
export type ReauthRequestApproveRequest = components['schemas']['ReauthRequestApproveRequest'];
export type ReauthRequestApproveResponse = components['schemas']['ReauthRequestApproveResponse'];
export type Problem = components['schemas']['Problem'];

export class DeviceApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly detail?: string;

  constructor(message: string, status: number, code?: string, detail?: string) {
    super(message);
    this.name = 'DeviceApiError';
    this.status = status;
    this.code = code;
    this.detail = detail;
  }
}

function toApiError(status: number, errorBody: unknown, fallback: string): DeviceApiError {
  if (errorBody && typeof errorBody === 'object') {
    const prob = errorBody as Partial<Problem>;
    const detail = typeof prob.detail === 'string' && prob.detail.trim() !== '' ? prob.detail : undefined;
    const title = typeof prob.title === 'string' && prob.title.trim() !== '' ? prob.title : undefined;
    const code = typeof prob.code === 'string' && prob.code.trim() !== '' ? prob.code : undefined;
    return new DeviceApiError(detail ?? title ?? fallback, status, code, detail);
  }
  return new DeviceApiError(`${fallback} (HTTP ${status})`, status);
}

export const DEVICES_QUERY_KEY = ['devices', 'list'] as const;
export const REAUTH_REQUESTS_QUERY_KEY = ['devices', 'reauth-requests'] as const;

export function deviceDetailsQueryKey(deviceId: string, days: number) {
  return ['devices', 'details', deviceId, days] as const;
}

export async function fetchDeviceDetails(
  client: ApiClient,
  deviceId: string,
  days = 14,
  signal?: AbortSignal,
): Promise<DeviceDetailsResponse> {
  const { data, error, response } = await client.GET('/api/v1/devices/{deviceId}/details', {
    params: {
      path: { deviceId },
      query: { days },
    },
    signal,
  });
  if (response.status !== 200 || !data) {
    throw toApiError(response.status, error, 'Failed to load device details');
  }
  return data;
}

export function useDeviceDetailsQuery(deviceId: string, days = 14, enabled = true) {
  const client = useApiClient();
  return useQuery<DeviceDetailsResponse, DeviceApiError>({
    queryKey: deviceDetailsQueryKey(deviceId, days),
    queryFn: ({ signal }) => fetchDeviceDetails(client, deviceId, days, signal),
    enabled: enabled && deviceId.trim() !== '',
  });
}

export async function fetchDevices(client: ApiClient, signal?: AbortSignal): Promise<Device[]> {
  const all: Device[] = [];
  let cursor: string | undefined;
  const maxPages = 20;

  for (let page = 0; page < maxPages; page += 1) {
    const { data, error, response } = await client.GET('/api/v1/devices', {
      params: {
        query: {
          limit: 200,
          ...(cursor ? { cursor } : {}),
        },
      },
      signal,
    });
    if (response.status !== 200 || !data) {
      throw toApiError(response.status, error, 'Failed to load devices');
    }
    const items = Array.isArray(data.items) ? data.items : [];
    all.push(...items);
    const nextCursor =
      typeof data.next_cursor === 'string' && data.next_cursor.trim() !== ''
        ? data.next_cursor.trim()
        : undefined;
    if (!nextCursor || nextCursor === cursor || items.length === 0) {
      break;
    }
    cursor = nextCursor;
  }

  return all;
}

export async function fetchReauthRequests(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<ReauthRequest[]> {
  const { data, error, response } = await client.GET('/api/v1/auth/reauth/requests', { signal });
  if (response.status === 403 || response.status === 404) {
    return [];
  }
  if (response.status !== 200 || !data) {
    throw toApiError(response.status, error, 'Failed to load re-authorization requests');
  }
  return Array.isArray(data.items) ? data.items : [];
}

export function useDevicesQuery(enabled = true) {
  const client = useApiClient();
  return useQuery<Device[], DeviceApiError>({
    queryKey: DEVICES_QUERY_KEY,
    queryFn: ({ signal }) => fetchDevices(client, signal),
    enabled,
  });
}

export function useReauthRequestsQuery(enabled = true) {
  const client = useApiClient();
  return useQuery<ReauthRequest[], DeviceApiError>({
    queryKey: REAUTH_REQUESTS_QUERY_KEY,
    queryFn: ({ signal }) => fetchReauthRequests(client, signal),
    enabled,
  });
}

export function useApproveDeviceLinkMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<DeviceLinkApproveResponse, DeviceApiError, DeviceLinkApproveRequest>({
    mutationFn: async (input) => {
      const { data, error, response } = await client.POST('/api/v1/devices/link/approve', {
        params: {
          header: {
            'Idempotency-Key': createIdempotencyKey('device-approve'),
          },
        },
        body: input,
      });
      if (response.status !== 200 || !data) {
        throw toApiError(response.status, error, 'Failed to approve device link');
      }
      return data;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: DEVICES_QUERY_KEY });
    },
  });
}

export function useRevokeDeviceMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<Device, DeviceApiError, string>({
    mutationFn: async (deviceId) => {
      const { data, error, response } = await client.POST('/api/v1/devices/{deviceId}/revoke', {
        params: {
          path: { deviceId },
          header: {
            'Idempotency-Key': createIdempotencyKey('device-revoke'),
          },
        },
        body: {},
      });
      if (response.status !== 200 || !data) {
        throw toApiError(response.status, error, 'Failed to revoke device');
      }
      return data;
    },
    onSuccess: (revoked) => {
      queryClient.setQueryData<Device[]>(DEVICES_QUERY_KEY, (prev) =>
        (prev ?? []).map((item) => (item.id === revoked.id ? revoked : item)),
      );
      void queryClient.invalidateQueries({ queryKey: DEVICES_QUERY_KEY });
      if (revoked.id) {
        void queryClient.invalidateQueries({ queryKey: ['devices', 'details', revoked.id] });
      }
    },
  });
}

export function useApproveReauthMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<
    ReauthRequestApproveResponse,
    DeviceApiError,
    { requestId: string; body: ReauthRequestApproveRequest }
  >({
    mutationFn: async ({ requestId, body }) => {
      const { data, error, response } = await client.POST(
        '/api/v1/auth/reauth/requests/{requestId}/approve',
        {
          params: {
            path: { requestId },
            header: {
              'Idempotency-Key': createIdempotencyKey('reauth-decision'),
            },
          },
          body,
        },
      );
      if (response.status !== 200 || !data) {
        throw toApiError(response.status, error, 'Failed to update re-authorization request');
      }
      return data;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: REAUTH_REQUESTS_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: DEVICES_QUERY_KEY });
    },
  });
}
