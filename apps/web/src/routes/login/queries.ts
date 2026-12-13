import { useMutation, useQuery } from '@tanstack/react-query';
import type { components, operations } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient, type ApiClient } from '../../app/api';

export type PublicAuthProvider = components['schemas']['PublicAuthProvider'];
export type PublicAuthProviderList = components['schemas']['PublicAuthProviderList'];
export type ChooserChallenge = components['schemas']['ChooserChallenge'];
export type ChooserAccount = components['schemas']['ChooserAccount'];
export type ChooseAccountBody =
  operations['chooseAccount']['requestBody']['content']['application/json'];
export type SessionResponse = components['schemas']['Session'];
export type ApiProblem = components['schemas']['Problem'];

export const AUTH_PROVIDERS_QUERY_KEY = ['auth', 'providers'] as const;

const ULID_PATTERN = /^[0-9A-HJKMNP-TV-Z]{26}$/;

/**
 * Validates an optional native-app loopback handoff ULID (CR-017).
 */
export function sanitizeHandoffId(raw: unknown): string | undefined {
  if (typeof raw !== 'string') {
    return undefined;
  }
  const trimmed = raw.trim().toUpperCase();
  return ULID_PATTERN.test(trimmed) ? trimmed : undefined;
}

/**
 * Validates that a provider `start_url` is strictly a same-origin relative path,
 * preventing open redirects to external or protocol-relative origins.
 */
export function sanitizeRelativeStartUrl(raw: string | undefined): string | undefined {
  if (!raw) {
    return undefined;
  }
  const trimmed = raw.trim();
  if (!trimmed.startsWith('/') || trimmed.startsWith('//') || trimmed.startsWith('/\\')) {
    return undefined;
  }
  if (/[\r\n]/.test(trimmed)) {
    return undefined;
  }
  return trimmed;
}

/**
 * Builds the safe relative `return_to` path for an OIDC / Google sign-in start URL,
 * preferring `/auth/app-complete?handoff=<id>` when a valid native loopback handoff is active.
 */
export function buildReturnToPath(options: {
  handoff?: string;
  redirect?: string;
}): string {
  const safeHandoff = sanitizeHandoffId(options.handoff);
  if (safeHandoff) {
    return `/auth/app-complete?handoff=${encodeURIComponent(safeHandoff)}`;
  }
  if (options.redirect) {
    return options.redirect;
  }
  return '/';
}

/**
 * Appends `return_to` safely to a validated relative start URL.
 */
export function buildProviderStartHref(
  startUrl: string,
  returnTo: string,
): string | undefined {
  const safeStart = sanitizeRelativeStartUrl(startUrl);
  if (!safeStart) {
    return undefined;
  }
  const parsed = new URL(safeStart, 'http://hugo.local');
  if (parsed.origin !== 'http://hugo.local') {
    return undefined;
  }
  parsed.searchParams.set('return_to', returnTo);
  return `${parsed.pathname}${parsed.search}${parsed.hash}`;
}

export interface ProvidersLoadResult {
  providers: PublicAuthProvider[];
  endpointMissing: boolean;
}

export async function fetchPublicAuthProviders(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<ProvidersLoadResult> {
  const { data, response } = await api.GET('/api/v1/auth/providers', { signal });
  if (response.status === 404) {
    return { providers: [], endpointMissing: true };
  }
  if (!response.ok || !data) {
    throw new Error('Unable to load sign-in providers. Please retry.');
  }
  return {
    providers: Array.isArray(data.items) ? data.items : [],
    endpointMissing: false,
  };
}

export function usePublicAuthProvidersQuery(enabled = true) {
  const api = useApiClient();
  return useQuery({
    queryKey: AUTH_PROVIDERS_QUERY_KEY,
    queryFn: ({ signal }) => fetchPublicAuthProviders(api, signal),
    enabled,
    retry: false,
    staleTime: 60_000,
  });
}

export interface SsoStartResult {
  authorizeUrl: string;
}

/**
 * Starts OIDC authorization through `GET /api/v1/auth/sso/start` (`ssoStart`).
 * Supports both JSON `{ authorize_url }` / `{ url }` responses and `Location` redirect responses.
 */
export async function startSsoAuthorization(
  api: ApiClient,
  params: { idp?: string; redirect?: string },
): Promise<SsoStartResult> {
  const { data, response } = await api.GET('/api/v1/auth/sso/start', {
    params: {
      query: {
        ...(params.idp ? { idp: params.idp } : {}),
        ...(params.redirect ? { redirect: params.redirect } : {}),
      },
    },
  });

  const locationHeader = response.headers.get('location');
  if (locationHeader) {
    return { authorizeUrl: locationHeader };
  }

  if (response.ok && data && typeof data === 'object') {
    const record = data as Record<string, unknown>;
    const candidate =
      (typeof record.authorize_url === 'string' && record.authorize_url) ||
      (typeof record.authorization_url === 'string' && record.authorization_url) ||
      (typeof record.url === 'string' && record.url) ||
      (typeof record.redirect_url === 'string' && record.redirect_url);
    if (candidate) {
      return { authorizeUrl: candidate };
    }
  }

  if (response.status === 302 || response.status === 303 || response.status === 307) {
    if (response.url) {
      return { authorizeUrl: response.url };
    }
  }

  if (response.status === 401 || response.status === 403) {
    throw new Error('Sign-in was refused. Check with your workspace administrator and try again.');
  }

  throw new Error('Unable to start single sign-on. Please retry.');
}

export type AuthExchangeOutcome =
  | { kind: 'session'; session: SessionResponse }
  | { kind: 'chooser'; challenge: ChooserChallenge };

function isChooserChallenge(value: unknown): value is ChooserChallenge {
  if (!value || typeof value !== 'object') {
    return false;
  }
  const rec = value as Record<string, unknown>;
  return typeof rec.chooser_ticket === 'string' && Array.isArray(rec.accounts);
}

/**
 * Exchanges an OIDC callback `code` + `state` via `GET /api/v1/auth/sso/callback`.
 * Never includes emails or tokens in thrown error messages (`AUTH-TENANCY.md` §4).
 */
export async function exchangeSsoCallback(
  api: ApiClient,
  params: { code: string; state: string },
): Promise<AuthExchangeOutcome> {
  const { data, response } = await api.GET('/api/v1/auth/sso/callback', {
    params: {
      query: {
        code: params.code,
        state: params.state,
      },
    },
  });

  if (response.status === 202 && isChooserChallenge(data)) {
    return { kind: 'chooser', challenge: data };
  }
  if (response.ok && data) {
    if (isChooserChallenge(data)) {
      return { kind: 'chooser', challenge: data };
    }
    return { kind: 'session', session: data as SessionResponse };
  }
  if (response.status === 401 || response.status === 403) {
    throw new Error('Sign-in could not be completed. Verify your account link or try again.');
  }
  throw new Error('Sign-in failed due to a temporary server error. Please retry.');
}

/**
 * Completes a 202 multi-account chooser challenge via `POST /api/v1/auth/choose-account`.
 */
export async function submitChooseAccount(
  api: ApiClient,
  body: ChooseAccountBody,
): Promise<SessionResponse> {
  const { data, response } = await api.POST('/api/v1/auth/choose-account', {
    body,
    headers: {
      'Idempotency-Key': createIdempotencyKey('choose-account'),
    },
  });

  if (response.ok && data) {
    return data;
  }
  if (response.status === 401 || response.status === 403) {
    throw new Error('Account selection could not be completed. Please sign in again.');
  }
  throw new Error('Unable to complete account selection. Please retry.');
}

export function useSsoStartMutation() {
  const api = useApiClient();
  return useMutation({
    mutationFn: (params: { idp?: string; redirect?: string }) =>
      startSsoAuthorization(api, params),
  });
}

export function useChooseAccountMutation() {
  const api = useApiClient();
  return useMutation({
    mutationFn: (body: ChooseAccountBody) => submitChooseAccount(api, body),
  });
}
