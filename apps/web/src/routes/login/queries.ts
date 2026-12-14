import { useMutation, useQuery } from '@tanstack/react-query';
import type { components, operations } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient, type ApiClient } from '../../app/api';
import { sanitizeRedirectPath } from '../../app/auth';

export type PublicAuthProvider = components['schemas']['PublicAuthProvider'];
export type PublicAuthProviderList = components['schemas']['PublicAuthProviderList'];
export type ChooserChallenge = components['schemas']['ChooserChallenge'];
export type ChooserAccount = components['schemas']['ChooserAccount'];
export type ChooseAccountBody =
  operations['chooseAccount']['requestBody']['content']['application/json'];
export type PasswordLoginBody =
  operations['passwordLogin']['requestBody']['content']['application/json'];
export type SessionResponse = components['schemas']['Session'];
export type ApiProblem = components['schemas']['Problem'];

const LEADING_AUTH_VERB_PATTERN = /^(sign in|continue|log in)\b/i;

/**
 * Formats an identity provider display name into a clean CTA label without
 * double-verb prefixes such as "Sign in with Continue with Google".
 */
export function formatProviderButtonLabel(
  displayName: string | undefined,
  fallback: string,
): string {
  const trimmed = displayName?.trim() ?? '';
  if (trimmed === '') {
    return fallback;
  }
  if (LEADING_AUTH_VERB_PATTERN.test(trimmed)) {
    return trimmed;
  }
  return `Sign in with ${trimmed}`;
}

export const AUTH_PROVIDERS_QUERY_KEY = ['auth', 'providers'] as const;
export const PENDING_HANDOFF_STORAGE_KEY = 'hugo.app_auth.pending_handoff';
export const PENDING_HANDOFF_TTL_MS = 600_000;
export const LOGIN_RETURN_PATH_STORAGE_KEY = 'hugo.login.return_path';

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
 * Validates that a top-level redirect target is either a safe same-origin relative path
 * or an `http:` / `https:` URL (blocking `javascript:`, `data:`, `vbscript:`, etc.).
 */
export function isSafeNavigationUrl(raw: string | undefined): boolean {
  if (!raw) {
    return false;
  }
  const trimmed = raw.trim();
  if (trimmed === '' || /[\r\n]/.test(trimmed)) {
    return false;
  }
  if (sanitizeRelativeStartUrl(trimmed)) {
    return true;
  }
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === 'https:' || parsed.protocol === 'http:';
  } catch {
    return false;
  }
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
  return sanitizeRedirectPath(options.redirect) ?? '/';
}

/**
 * Resolves the allowlisted origin root URI (`<origin>/`) required by
 * `GET /api/v1/auth/sso/start` (`start.go` exact-matches `party.RedirectURIs`).
 * Relative post-login destinations are stashed client-side in `sessionStorage`
 * and resumed on `/` once the session is established.
 */
export function buildAllowlistedReturnToOrigin(origin?: string): string {
  const rawOrigin =
    origin ??
    (typeof window !== 'undefined' &&
    window.location?.origin &&
    window.location.origin !== 'null'
      ? window.location.origin
      : 'https://hugo.localtest.me');
  try {
    const parsed = new URL('/', rawOrigin);
    if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
      return parsed.toString();
    }
  } catch {
    // Fall through to safe default origin.
  }
  return 'https://hugo.localtest.me/';
}

/**
 * Persists a sanitized relative post-login destination in `sessionStorage` so
 * `GET /api/v1/auth/sso/start` can use the exact allowlisted origin root `<origin>/`
 * as `return_to` and still resume deep links or `/auth/app-complete?handoff=...`.
 */
export function stashLoginReturnPath(relativePath: string): void {
  if (typeof window === 'undefined') {
    return;
  }
  const safe = sanitizeRedirectPath(relativePath);
  if (!safe || safe === '/') {
    try {
      window.sessionStorage?.removeItem(LOGIN_RETURN_PATH_STORAGE_KEY);
    } catch {
      // Ignore storage failures.
    }
    return;
  }
  try {
    window.sessionStorage?.setItem(LOGIN_RETURN_PATH_STORAGE_KEY, safe);
  } catch {
    // Ignore storage quota or private-mode failures.
  }
}

/**
 * Reads and clears any stashed post-login relative destination path.
 */
export function takePendingLoginReturnPath(): string | undefined {
  if (typeof window === 'undefined') {
    return undefined;
  }
  try {
    const raw = window.sessionStorage?.getItem(LOGIN_RETURN_PATH_STORAGE_KEY);
    window.sessionStorage?.removeItem(LOGIN_RETURN_PATH_STORAGE_KEY);
    return sanitizeRedirectPath(raw);
  } catch {
    return undefined;
  }
}

/**
 * Validates that a string is a syntactically valid email address (local@domain.tld)
 * for SSO login and password reset confirmation forms (`CR-026`).
 */
export function isValidEmailAddress(raw: string): boolean {
  const trimmed = raw.trim();
  if (trimmed === '' || trimmed.length > 320 || /\s/.test(trimmed)) {
    return false;
  }
  const atIdx = trimmed.indexOf('@');
  if (atIdx <= 0 || atIdx !== trimmed.lastIndexOf('@')) {
    return false;
  }
  const domain = trimmed.slice(atIdx + 1);
  if (
    domain === '' ||
    !domain.includes('.') ||
    domain.startsWith('.') ||
    domain.endsWith('.') ||
    domain.includes('..')
  ) {
    return false;
  }
  return true;
}

/**
 * Appends `return_to` (exact allowlisted origin root `<origin>/`) and an
 * optional `login_hint` email safely to a validated relative provider
 * `start_url` (`GET /api/v1/auth/sso/start`).
 */
export function buildProviderStartHref(
  startUrl: string,
  origin?: string,
  loginHint?: string,
): string | undefined {
  const safeStart = sanitizeRelativeStartUrl(startUrl);
  if (!safeStart) {
    return undefined;
  }
  const parsed = new URL(safeStart, 'http://hugo.local');
  if (parsed.origin !== 'http://hugo.local') {
    return undefined;
  }
  parsed.searchParams.set('return_to', buildAllowlistedReturnToOrigin(origin));
  const trimmedHint = loginHint?.trim();
  if (trimmedHint) {
    parsed.searchParams.set('login_hint', trimmedHint);
  }
  return `${parsed.pathname}${parsed.search}`;
}

/**
 * Persists a validated native-app loopback handoff ULID in `localStorage`
 * (`hugo.app_auth.pending_handoff`, matching `CAP-AUTH-WEB-LOOPBACK` `pendingHandoff.ts`)
 * and defensively strips any unexpected URL fragment from `window.location.hash`.
 */
export function persistHandoffAndStripHash(
  safeHandoff: string | undefined,
  now = Date.now(),
): void {
  if (typeof window === 'undefined') {
    return;
  }

  if (safeHandoff) {
    try {
      window.localStorage?.setItem(
        PENDING_HANDOFF_STORAGE_KEY,
        JSON.stringify({ id: safeHandoff, exp: now + PENDING_HANDOFF_TTL_MS }),
      );
    } catch {
      // Ignore storage quota or private-mode failures.
    }
  }

  if (window.location.hash && window.location.hash !== '#') {
    const cleanUrl = `${window.location.pathname}${window.location.search}`;
    try {
      window.history.replaceState(window.history.state, '', cleanUrl);
    } catch {
      // Ignore history API restrictions.
    }
  }
}

export interface ProvidersLoadResult {
  providers: PublicAuthProvider[];
}

export async function fetchPublicAuthProviders(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<ProvidersLoadResult> {
  const { data, response } = await api.GET('/api/v1/auth/providers', { signal });
  if (!response.ok || !data) {
    throw new Error('Unable to load sign-in providers. Please retry.');
  }
  return {
    providers: Array.isArray(data.items) ? data.items : [],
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

export function useChooseAccountMutation() {
  const api = useApiClient();
  return useMutation({
    mutationFn: (body: ChooseAccountBody) => submitChooseAccount(api, body),
  });
}

/**
 * Authenticates via first-party username/email + password (`POST /api/v1/auth/password/login`).
 * Returns either a single-account `Session` (200) or a multi-account `ChooserChallenge` (202).
 * Never echoes raw credentials or reveals account existence on refusal (`AUTH-TENANCY.md` §12).
 */
export async function submitPasswordLogin(
  api: ApiClient,
  body: PasswordLoginBody,
): Promise<AuthExchangeOutcome> {
  const { data, response } = await api.POST('/api/v1/auth/password/login', {
    body,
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
  if (response.status === 429) {
    throw new Error('Too many sign-in attempts. Please wait a moment and try again.');
  }
  if (response.status === 422) {
    throw new Error('Enter both your username or email and password.');
  }
  if (response.status === 401 || response.status === 403) {
    throw new Error('Invalid username, email, or password.');
  }
  throw new Error('Sign-in failed due to a temporary server error. Please retry.');
}

export function usePasswordLoginMutation() {
  const api = useApiClient();
  return useMutation({
    mutationFn: (body: PasswordLoginBody) => submitPasswordLogin(api, body),
  });
}
