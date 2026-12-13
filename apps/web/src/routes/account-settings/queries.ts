import type { ApiClient, components } from '@hugo/api-client-ts';
import { createIdempotencyKey } from '../../app/api';

export type Me = components['schemas']['Me'];
export type UserProfile = components['schemas']['UserProfile'];
export type Account = components['schemas']['Account'];
export type NotificationEndpoint = components['schemas']['NotificationEndpoint'];
export type NotificationEndpointList = components['schemas']['NotificationEndpointList'];
export type PushToken = components['schemas']['PushToken'];
export type RegisterPushTokenRequest = components['schemas']['RegisterPushTokenRequest'];
export type StorageSummary = components['schemas']['StorageSummary'];
export type MFASitePolicy = components['schemas']['MFASitePolicy'];
export type MFASitePolicyInput = components['schemas']['MFASitePolicyInput'];

export const SETTINGS_PROFILE_KEY = ['settings', 'me-profile'] as const;
export const SETTINGS_ENDPOINTS_KEY = ['settings', 'notification-endpoints'] as const;
export const SETTINGS_STORAGE_KEY = ['settings', 'storage-summary'] as const;
export const SETTINGS_MFA_POLICIES_KEY = ['settings', 'mfa-site-policies'] as const;

export function settingsAccountKey(accountId: string) {
  return ['settings', 'account', accountId] as const;
}

export class SettingsApiError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.name = 'SettingsApiError';
    this.status = status;
  }
}

export function extractSettingsError(error: unknown, fallback: string): string {
  if (error && typeof error === 'object') {
    const rec = error as Record<string, unknown>;
    if (typeof rec.detail === 'string' && rec.detail.trim() !== '') {
      return rec.detail;
    }
    if (typeof rec.title === 'string' && rec.title.trim() !== '') {
      return rec.title;
    }
    if (typeof rec.message === 'string' && rec.message.trim() !== '') {
      return rec.message;
    }
  }
  return fallback;
}

export async function fetchSettingsProfile(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<UserProfile | null> {
  const { data, error, response } = await api.GET('/api/v1/me/profile', { signal });
  if (error || !response.ok) {
    throw new SettingsApiError(
      extractSettingsError(
        error,
        response.status === 403
          ? 'You do not have permission to read account profile settings (HTTP 403).'
          : `Failed to load account profile (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }
  return data ?? null;
}

export async function fetchSettingsAccount(
  api: ApiClient,
  accountId: string,
  signal?: AbortSignal,
): Promise<Account | null> {
  const { data, error, response } = await api.GET('/api/v1/accounts/{accountId}', {
    params: { path: { accountId } },
    signal,
  });
  if (response.status === 404) {
    return null;
  }
  if (error || !response.ok) {
    throw new SettingsApiError(
      extractSettingsError(error, `Failed to load account details (HTTP ${response.status}).`),
      response.status,
    );
  }
  return data ?? null;
}

export async function fetchNotificationEndpoints(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<NotificationEndpoint[]> {
  const { data, error, response } = await api.GET('/api/v1/notifications/endpoints', { signal });
  if (error || !response.ok) {
    throw new SettingsApiError(
      extractSettingsError(
        error,
        response.status === 403
          ? 'You do not have permission to read notification endpoints (HTTP 403).'
          : `Failed to load notification endpoints (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }
  return data?.items ?? [];
}

export async function registerWebPushEndpoint(
  api: ApiClient,
  input: {
    token: string;
    deviceName: string;
    appVersion: string;
  },
): Promise<PushToken> {
  const body: RegisterPushTokenRequest = {
    platform: 'web',
    token: input.token,
    endpoint_kind: 'web',
    device_name: input.deviceName,
    app_version: input.appVersion,
  };
  const { data, error, response } = await api.POST('/api/v1/push/tokens', {
    params: {
      header: { 'Idempotency-Key': createIdempotencyKey('push-reg') },
    },
    body,
  });
  if (error || !response.ok || !data) {
    throw new SettingsApiError(
      extractSettingsError(
        error,
        response.status === 403
          ? 'Permission denied registering web push notifications (HTTP 403).'
          : `Failed to register web push token (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }
  return data;
}

export async function deleteWebPushEndpoint(api: ApiClient, tokenId: string): Promise<void> {
  const { error, response } = await api.DELETE('/api/v1/push/tokens/{tokenId}', {
    params: {
      path: { tokenId },
      header: { 'Idempotency-Key': createIdempotencyKey('push-del') },
    },
  });
  if (error || (!response.ok && response.status !== 204)) {
    throw new SettingsApiError(
      extractSettingsError(
        error,
        response.status === 403
          ? 'Permission denied removing web push registration (HTTP 403).'
          : `Failed to remove web push token (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }
}

export async function fetchStorageSummaryOptional(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<StorageSummary | null> {
  const { data, error, response } = await api.GET('/api/v1/storage/summary', { signal });
  if (response.status === 404 || response.status === 403) {
    return null;
  }
  if (error || !response.ok) {
    throw new SettingsApiError(
      extractSettingsError(error, `Failed to load storage summary (HTTP ${response.status}).`),
      response.status,
    );
  }
  return data ?? null;
}

export async function fetchMfaSitePoliciesOptional(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<MFASitePolicy[]> {
  const { data, error, response } = await api.GET('/api/v1/mfa/site-policies', { signal });
  if (response.status === 404 || response.status === 403) {
    return [];
  }
  if (error || !response.ok) {
    throw new SettingsApiError(
      extractSettingsError(error, `Failed to load MFA site policies (HTTP ${response.status}).`),
      response.status,
    );
  }
  return data?.items ?? [];
}

export async function upsertMfaSitePolicy(
  api: ApiClient,
  input: MFASitePolicyInput,
): Promise<MFASitePolicy> {
  const { data, error, response } = await api.PUT('/api/v1/mfa/site-policies', {
    params: {
      header: { 'Idempotency-Key': createIdempotencyKey('mfa-policy') },
    },
    body: input,
  });
  if (error || !response.ok || !data) {
    throw new SettingsApiError(
      extractSettingsError(
        error,
        response.status === 403
          ? 'Permission denied updating MFA site policy (HTTP 403).'
          : `Failed to save MFA site policy (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }
  return data;
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let value = bytes;
  let unitIndex = 0;
  while (value >= 1024 && unitIndex < units.length - 1) {
    value /= 1024;
    unitIndex += 1;
  }
  return `${value.toFixed(value >= 10 || unitIndex === 0 ? 0 : 1)} ${units[unitIndex]}`;
}
