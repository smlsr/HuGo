import type { ApiClient, components } from '@hugo/api-client-ts';

export type NotificationMessage = components['schemas']['NotificationMessage'];
export type NotificationMessageList = components['schemas']['NotificationMessageList'];
export type NotificationEndpoint = components['schemas']['NotificationEndpoint'];
export type NotificationEndpointList = components['schemas']['NotificationEndpointList'];
export type NotificationEndpointKind = components['schemas']['NotificationEndpointKind'];
export type NotificationPriority = components['schemas']['NotificationPriority'];
export type NotificationScope = components['schemas']['NotificationScope'];
export type SendNotificationRequest = components['schemas']['SendNotificationRequest'];

export const HUMAN_ENDPOINT_KINDS: ReadonlySet<NotificationEndpointKind> = new Set([
  'ios',
  'macos',
  'windows',
  'android',
  'web',
]);

export function isHumanNotificationEndpoint(kind: NotificationEndpointKind): boolean {
  switch (kind) {
    case 'ios':
    case 'macos':
    case 'windows':
    case 'android':
    case 'web':
      return true;
    case 'companion':
      return false;
    default: {
      const _exhaustive: never = kind;
      return _exhaustive;
    }
  }
}

export function sanitizeMediaUrl(raw?: string | null): string | undefined {
  if (!raw) return undefined;
  const trimmed = raw.trim();
  if (!trimmed) return undefined;
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol === 'https:' && parsed.hostname) {
      return parsed.toString();
    }
  } catch {
    return undefined;
  }
  return undefined;
}

export function sanitizeActionUrl(raw?: string | null): string | undefined {
  if (!raw) return undefined;
  const trimmed = raw.trim();
  if (!trimmed) return undefined;
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol === 'https:' && parsed.hostname) {
      return parsed.toString();
    }
    if (parsed.protocol === 'hugo:' && (parsed.hostname || parsed.pathname)) {
      return trimmed;
    }
  } catch {
    return undefined;
  }
  return undefined;
}

export async function listNotifications(
  client: ApiClient,
  query?: { cursor?: string; limit?: number; unread_only?: boolean },
): Promise<NotificationMessageList> {
  const { data, error } = await client.GET('/api/v1/notifications', {
    params: { query },
  });
  if (error || !data) {
    throw new Error(error?.detail ?? error?.title ?? 'Failed to load notifications');
  }
  return data;
}

export async function listNotificationEndpoints(
  client: ApiClient,
): Promise<NotificationEndpointList> {
  const { data, error } = await client.GET('/api/v1/notifications/endpoints');
  if (error || !data) {
    throw new Error(error?.detail ?? error?.title ?? 'Failed to load notification endpoints');
  }
  return data;
}

export async function sendNotification(
  client: ApiClient,
  body: SendNotificationRequest,
  idempotencyKey?: string,
): Promise<NotificationMessage> {
  const { data, error } = await client.POST('/api/v1/notifications/send', {
    params: idempotencyKey ? { header: { 'Idempotency-Key': idempotencyKey } } : undefined,
    body,
  });
  if (error || !data) {
    throw new Error(error?.detail ?? error?.title ?? 'Failed to send notification');
  }
  return data;
}

export async function markNotificationRead(
  client: ApiClient,
  notificationId: string,
  idempotencyKey?: string,
): Promise<NotificationMessage> {
  const { data, error } = await client.POST('/api/v1/notifications/{notificationId}/read', {
    params: {
      path: { notificationId },
      ...(idempotencyKey ? { header: { 'Idempotency-Key': idempotencyKey } } : {}),
    },
  });
  if (error || !data) {
    throw new Error(error?.detail ?? error?.title ?? 'Failed to mark notification read');
  }
  return data;
}
