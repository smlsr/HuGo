import type { components } from '@hugo/api-client-ts';

export type AppAuthCallbackMode = components['schemas']['AppAuthCallbackMode'];

export const LOOPBACK_CALLBACK_PATH = '/auth/callback';
export const DEEP_LINK_CALLBACK_URL = 'hugo://auth/callback';
export const HANDOFF_KEY_HEADER = 'X-Hugo-Handoff-Key';

export interface LoopbackPostPayload {
  handoff_id: string;
  exchange_code: string;
  state: string;
  handoff_key?: string;
}

export type CallbackValidationResult =
  | { readonly valid: true; readonly url: string }
  | { readonly valid: false; readonly reason: string };

/**
 * Strictly accepts ONLY `http://127.0.0.1:<port>/auth/callback` or
 * `http://[::1]:<port>/auth/callback` with an explicit port (1..65535),
 * no credentials, no query parameters, and no URL fragment.
 */
export function isAllowedLoopbackCallbackUrl(rawUrl: string): boolean {
  const trimmed = rawUrl.trim();
  if (!trimmed) {
    return false;
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return false;
  }
  if (parsed.protocol !== 'http:') {
    return false;
  }
  if (parsed.username !== '' || parsed.password !== '') {
    return false;
  }
  if (parsed.search !== '' || parsed.hash !== '') {
    return false;
  }
  if (parsed.pathname !== LOOPBACK_CALLBACK_PATH) {
    return false;
  }
  const host = parsed.hostname.toLowerCase();
  if (host !== '127.0.0.1' && host !== '[::1]' && host !== '::1') {
    return false;
  }
  if (!parsed.port || !/^\d+$/.test(parsed.port)) {
    return false;
  }
  const portNum = Number(parsed.port);
  return Number.isInteger(portNum) && portNum >= 1 && portNum <= 65535;
}

/**
 * Strictly accepts ONLY `hugo://auth/callback` for mobile deep-link handoff.
 */
export function isAllowedDeepLinkCallbackUrl(rawUrl: string): boolean {
  const trimmed = rawUrl.trim();
  if (trimmed !== DEEP_LINK_CALLBACK_URL) {
    return false;
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return false;
  }
  return (
    parsed.protocol === 'hugo:' &&
    parsed.hostname.toLowerCase() === 'auth' &&
    parsed.pathname === '/callback' &&
    parsed.search === '' &&
    parsed.hash === '' &&
    parsed.username === '' &&
    parsed.password === ''
  );
}

/**
 * Validates the callback URL returned by `completeAppAuthHandoff` before the
 * browser makes any local POST or deep-link handoff attempt.
 */
export function validateClientCallbackUrl(
  mode: AppAuthCallbackMode,
  rawUrl: string | undefined,
): CallbackValidationResult {
  switch (mode) {
    case 'loopback_post': {
      if (!rawUrl || !isAllowedLoopbackCallbackUrl(rawUrl)) {
        return {
          valid: false,
          reason:
            'Callback URL rejected: only http://127.0.0.1:<port>/auth/callback or http://[::1]:<port>/auth/callback is allowed.',
        };
      }
      return { valid: true, url: rawUrl.trim() };
    }
    case 'deep_link': {
      if (!rawUrl || !isAllowedDeepLinkCallbackUrl(rawUrl)) {
        return {
          valid: false,
          reason: 'Callback URL rejected: only hugo://auth/callback is allowed for mobile deep-link handoff.',
        };
      }
      return { valid: true, url: rawUrl.trim() };
    }
    case 'manual_code': {
      return { valid: true, url: '' };
    }
    default: {
      const _exhaustive: never = mode;
      return { valid: false, reason: `Unsupported callback mode: ${String(_exhaustive)}` };
    }
  }
}

export async function postToLoopback(
  callbackUrl: string,
  payload: LoopbackPostPayload,
  fetchFn: typeof fetch = fetch,
): Promise<void> {
  if (!isAllowedLoopbackCallbackUrl(callbackUrl)) {
    throw new Error('Refused to POST handoff code to non-loopback URL');
  }
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
  };
  if (payload.handoff_key) {
    headers[HANDOFF_KEY_HEADER] = payload.handoff_key;
  }
  const resp = await fetchFn(callbackUrl, {
    method: 'POST',
    mode: 'cors',
    credentials: 'omit',
    cache: 'no-store',
    headers,
    body: JSON.stringify({
      handoff_id: payload.handoff_id,
      exchange_code: payload.exchange_code,
      state: payload.state,
    }),
  });
  if (!resp.ok) {
    throw new Error(`Loopback listener returned HTTP ${resp.status}`);
  }
}
