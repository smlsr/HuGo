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

export interface NotificationEndpointsResult {
  items: NotificationEndpoint[];
  /** False when the server returns HTTP 501 (planned) or 404 for notification endpoints. */
  available: boolean;
}

export async function fetchNotificationEndpoints(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<NotificationEndpointsResult> {
  const { data, error, response } = await api.GET('/api/v1/notifications/endpoints', { signal });
  if (response.status === 501 || response.status === 404) {
    return { items: [], available: false };
  }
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
  return { items: data?.items ?? [], available: true };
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
  if (response.status === 204 || response.status === 404) {
    return;
  }
  if (error || !response.ok) {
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
  if (response.status === 404 || response.status === 403 || response.status === 501) {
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
  if (response.status === 404 || response.status === 403 || response.status === 501) {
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

export function normalizeMfaDomain(raw: string): string {
  return raw.trim().toLowerCase().replace(/\.+$/, '');
}

/**
 * Builds an `MFASitePolicyInput` payload strictly restricted to the OpenAPI
 * schema properties (`additionalProperties: false` — never copying read-only
 * fields such as `has_vault_totp` or `updated_at` from GET rows).
 */
export function buildMfaSitePolicyPayload(
  existing: MFASitePolicy | undefined,
  edits: {
    domain: string;
    prefer_local_host_profile: boolean;
    allow_mail_otp_match: boolean;
    allow_sms_otp_match: boolean;
  },
): MFASitePolicyInput {
  const normalizedDomain = normalizeMfaDomain(edits.domain);
  const matchesExisting =
    existing !== undefined && normalizeMfaDomain(existing.domain) === normalizedDomain;

  const payload: MFASitePolicyInput = {
    domain: normalizedDomain,
    prefer_local_host_profile: edits.prefer_local_host_profile,
    allow_mail_otp_match: edits.allow_mail_otp_match,
    allow_sms_otp_match: edits.allow_sms_otp_match,
  };

  if (matchesExisting && existing) {
    if (existing.id) payload.id = existing.id;
    if (existing.bot_id) payload.bot_id = existing.bot_id;
    if (existing.vault_totp_secret_id) {
      payload.vault_totp_secret_id = existing.vault_totp_secret_id;
    }
    if (existing.otp_sender_allowlist !== undefined) {
      payload.otp_sender_allowlist = [...existing.otp_sender_allowlist];
    }
    if (existing.otp_window_sec !== undefined) {
      payload.otp_window_sec = existing.otp_window_sec;
    }
    if (existing.max_attempts !== undefined) {
      payload.max_attempts = existing.max_attempts;
    }
  }

  return payload;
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
