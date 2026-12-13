import { useMutation } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';

export type DeviceLinkApproveRequest = components['schemas']['DeviceLinkApproveRequest'];
export type DeviceLinkApproveResponse = components['schemas']['DeviceLinkApproveResponse'];
export type Problem = components['schemas']['Problem'];

export class DeviceLinkApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly detail?: string;

  constructor(message: string, status: number, code?: string, detail?: string) {
    super(message);
    this.name = 'DeviceLinkApiError';
    this.status = status;
    this.code = code;
    this.detail = detail;
  }
}

function toApiError(status: number, errorBody: unknown, fallback: string): DeviceLinkApiError {
  if (errorBody && typeof errorBody === 'object') {
    const prob = errorBody as Partial<Problem>;
    const detail = typeof prob.detail === 'string' && prob.detail.trim() !== '' ? prob.detail : undefined;
    const title = typeof prob.title === 'string' && prob.title.trim() !== '' ? prob.title : undefined;
    const code = typeof prob.code === 'string' && prob.code.trim() !== '' ? prob.code : undefined;
    return new DeviceLinkApiError(detail ?? title ?? fallback, status, code, detail);
  }
  if (status === 410) {
    return new DeviceLinkApiError(
      'That device link code has expired. Generate a fresh code on your device and try again.',
      status,
      'link_expired',
    );
  }
  return new DeviceLinkApiError(`${fallback} (HTTP ${status})`, status);
}

export function useApproveLinkCodeMutation() {
  const client = useApiClient();

  return useMutation<DeviceLinkApproveResponse, DeviceLinkApiError, DeviceLinkApproveRequest>({
    mutationFn: async (body) => {
      const { data, error, response } = await client.POST('/api/v1/devices/link/approve', {
        params: {
          header: {
            'Idempotency-Key': createIdempotencyKey('link-approve'),
          },
        },
        body,
      });
      if (response.status !== 200 || !data) {
        throw toApiError(response.status, error, 'Unable to approve device link code');
      }
      return data;
    },
  });
}
