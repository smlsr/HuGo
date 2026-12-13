import {
  createContext,
  createElement,
  useContext,
  useEffect,
  useMemo,
  useRef,
  type ReactNode,
} from 'react';
import {
  createApiClient,
  type ApiClient,
  type ApiClientOptions,
  type components,
  type operations,
  type paths,
} from '@hugo/api-client-ts';

export type { ApiClient, ApiClientOptions, components, operations, paths };

export interface SessionTokens {
  accessToken?: string;
  refreshToken?: string;
  expiresAt?: string;
}

export interface SessionTokenStore {
  getTokens(): SessionTokens | null;
  setTokens(tokens: SessionTokens | null): void;
  subscribe?(listener: () => void): () => void;
}

export function createMemoryTokenStore(
  initial: SessionTokens | null = null,
): SessionTokenStore {
  let current: SessionTokens | null = initial ? { ...initial } : null;
  const listeners = new Set<() => void>();

  return {
    getTokens() {
      return current ? { ...current } : null;
    },
    setTokens(tokens) {
      current = tokens ? { ...tokens } : null;
      for (const listener of listeners) {
        listener();
      }
    },
    subscribe(listener) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
  };
}

function readNonEmptyString(record: Record<string, unknown>, keys: readonly string[]): string | undefined {
  for (const key of keys) {
    const val = record[key];
    if (typeof val === 'string' && val.trim() !== '') {
      return val.trim();
    }
  }
  return undefined;
}

/**
 * Extracts session tokens from the generated OpenAPI `Session` payload.
 * Never logs token values.
 */
export function extractSessionTokens(
  session: components['schemas']['Session'] | undefined,
): SessionTokens | null {
  if (!session || typeof session !== 'object') {
    return null;
  }
  const record = session as Record<string, unknown>;
  const accessToken = readNonEmptyString(record, ['access_token', 'accessToken', 'token']);
  const refreshToken = readNonEmptyString(record, ['refresh_token', 'refreshToken']);
  let expiresAt = readNonEmptyString(record, ['expires_at', 'expiresAt']);
  if (!expiresAt) {
    const expiresIn = record.expires_in ?? record.expiresIn;
    if (typeof expiresIn === 'number' && Number.isFinite(expiresIn) && expiresIn > 0) {
      expiresAt = new Date(Date.now() + expiresIn * 1000).toISOString();
    }
  }
  if (!accessToken && !refreshToken) {
    return null;
  }
  return { accessToken, refreshToken, expiresAt };
}

let idempotencyCounter = 0;

/**
 * Creates a collision-resistant `Idempotency-Key` for mutating API requests.
 */
export function createIdempotencyKey(prefix = 'web'): string {
  const safePrefix = prefix.replace(/[^a-zA-Z0-9_-]/g, '') || 'web';
  const cryptoObj = globalThis.crypto;
  if (cryptoObj && typeof cryptoObj.randomUUID === 'function') {
    return `${safePrefix}-${cryptoObj.randomUUID()}`;
  }
  if (cryptoObj && typeof cryptoObj.getRandomValues === 'function') {
    const bytes = new Uint8Array(16);
    cryptoObj.getRandomValues(bytes);
    const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
    return `${safePrefix}-${hex}`;
  }
  idempotencyCounter += 1;
  return `${safePrefix}-${Date.now().toString(36)}-${idempotencyCounter.toString(36)}`;
}

const AUTH_BYPASS_PATHS = new Set<string>([
  '/api/v1/auth/refresh',
  '/api/v1/auth/login',
  '/api/v1/auth/password/login',
  '/api/v1/auth/signup',
  '/api/v1/auth/providers',
  '/api/v1/auth/sso/start',
  '/api/v1/auth/sso/callback',
  '/api/v1/auth/choose-account',
  '/api/v1/auth/logout',
  '/api/v1/healthz',
  '/healthz',
  '/readyz',
]);

function normalizePathname(rawUrl: string, baseOrigin: string): { pathname: string; origin: string } | null {
  try {
    const parsed = new URL(rawUrl, baseOrigin);
    return { pathname: parsed.pathname, origin: parsed.origin };
  } catch {
    return null;
  }
}

function resolveDefaultOrigin(): string {
  if (
    typeof globalThis.location !== 'undefined' &&
    typeof globalThis.location.origin === 'string' &&
    /^https?:\/\//i.test(globalThis.location.origin)
  ) {
    return globalThis.location.origin;
  }
  return 'http://localhost';
}

function resolveApiBaseUrl(baseUrl?: string): string {
  const defaultOrigin = resolveDefaultOrigin();
  const trimmed = baseUrl?.trim() ?? '';
  if (trimmed === '') {
    return defaultOrigin;
  }
  if (/^https?:\/\//i.test(trimmed)) {
    return trimmed;
  }
  try {
    return new URL(trimmed, defaultOrigin).toString().replace(/\/+$/, '');
  } catch {
    return defaultOrigin;
  }
}

function resolveApiOrigin(baseUrl: string): string {
  const resolved = resolveApiBaseUrl(baseUrl);
  try {
    return new URL(resolved).origin;
  } catch {
    return 'http://localhost';
  }
}

export interface HugoApiClientOptions {
  baseUrl?: string;
  fetch?: (input: Request) => Promise<Response>;
  credentials?: RequestCredentials;
  tokenStore?: SessionTokenStore;
  /**
   * When true (default), a 401 still attempts `POST /api/v1/auth/refresh` even
   * without an in-memory refresh token so HttpOnly cookie sessions can rotate.
   */
  allowCookieRefresh?: boolean;
  /** Invoked when a 401 refresh fails and the active session must be cleared. */
  onAuthFailure?: () => void;
  /** Invoked after a refresh call rotates session tokens. */
  onSessionRefreshed?: (tokens: SessionTokens | null) => void;
}

export interface HugoApiClientBundle {
  client: ApiClient;
  tokenStore: SessionTokenStore;
  refreshSession: (previousAccessToken?: string) => Promise<boolean>;
  getAccessToken: () => string | undefined;
}

/**
 * Builds a typed `@hugo/api-client-ts` client with automatic bearer injection,
 * same-origin token isolation, single-flight 401 session refresh, and one-shot retry.
 */
export function createHugoApiClient(
  options: HugoApiClientOptions = {},
): HugoApiClientBundle {
  const baseUrl = resolveApiBaseUrl(options.baseUrl);
  const credentials: RequestCredentials = options.credentials ?? 'include';
  const tokenStore = options.tokenStore ?? createMemoryTokenStore();
  const allowCookieRefresh = options.allowCookieRefresh ?? true;
  const apiOrigin = resolveApiOrigin(baseUrl);

  const rawFetch: (input: Request) => Promise<Response> =
    options.fetch ?? ((input: Request) => globalThis.fetch(input));

  // Dedicated refresh client that bypasses the 401 interceptor to prevent recursion.
  const refreshClient = createApiClient({
    baseUrl,
    credentials,
    fetch: rawFetch,
  });

  let inFlightRefresh: Promise<boolean> | null = null;

  const refreshSession = async (previousAccessToken?: string): Promise<boolean> => {
    const existing = tokenStore.getTokens();
    if (
      previousAccessToken !== undefined &&
      existing?.accessToken &&
      existing.accessToken !== previousAccessToken
    ) {
      return true;
    }

    if (inFlightRefresh !== null) {
      return inFlightRefresh;
    }

    const refreshToken = existing?.refreshToken;
    if (!refreshToken && !allowCookieRefresh) {
      tokenStore.setTokens(null);
      options.onAuthFailure?.();
      return false;
    }

    const runRefresh = async (): Promise<boolean> => {
      try {
        const body: Record<string, unknown> = refreshToken
          ? { refresh_token: refreshToken }
          : {};
        const { data, response } = await refreshClient.POST('/api/v1/auth/refresh', {
          params: {
            header: {
              'Idempotency-Key': createIdempotencyKey('refresh'),
            },
          },
          body,
        });

        if (response.status !== 200) {
          tokenStore.setTokens(null);
          options.onAuthFailure?.();
          return false;
        }

        const rotated = extractSessionTokens(data);
        if (rotated) {
          const merged: SessionTokens = {
            accessToken: rotated.accessToken ?? existing?.accessToken,
            refreshToken: rotated.refreshToken ?? existing?.refreshToken,
            expiresAt: rotated.expiresAt ?? existing?.expiresAt,
          };
          tokenStore.setTokens(merged);
          options.onSessionRefreshed?.(merged);
        } else {
          options.onSessionRefreshed?.(tokenStore.getTokens());
        }
        return true;
      } catch {
        tokenStore.setTokens(null);
        options.onAuthFailure?.();
        return false;
      } finally {
        inFlightRefresh = null;
      }
    };

    inFlightRefresh = runRefresh();
    return inFlightRefresh;
  };

  const wrappedFetch = async (input: Request): Promise<Response> => {
    const parsed = normalizePathname(input.url, apiOrigin);
    const isSameOrigin = parsed !== null && parsed.origin === apiOrigin;
    const isBypass = parsed !== null && AUTH_BYPASS_PATHS.has(parsed.pathname);

    const request = input;
    const callerSuppliedAuth = request.headers.has('Authorization');
    const storeToken = tokenStore.getTokens()?.accessToken;
    let attachedStoreToken: string | undefined;

    if (isSameOrigin && !isBypass && storeToken && !callerSuppliedAuth) {
      request.headers.set('Authorization', `Bearer ${storeToken}`);
      attachedStoreToken = storeToken;
    }

    const canRefresh = isSameOrigin && !isBypass && !callerSuppliedAuth;
    const retryClone = canRefresh ? request.clone() : null;

    let response: Response;
    try {
      response = await rawFetch(request);
    } catch (err) {
      void retryClone?.body?.cancel?.();
      throw err;
    }

    if (response.status !== 401 || !canRefresh || !retryClone) {
      void retryClone?.body?.cancel?.();
      return response;
    }

    if (request.signal?.aborted) {
      void retryClone.body?.cancel?.();
      return response;
    }

    const refreshed = await refreshSession(attachedStoreToken ?? storeToken);
    if (!refreshed || request.signal?.aborted) {
      void retryClone.body?.cancel?.();
      return response;
    }

    void response.body?.cancel?.();

    const nextToken = tokenStore.getTokens()?.accessToken;
    if (nextToken) {
      retryClone.headers.set('Authorization', `Bearer ${nextToken}`);
    } else if (attachedStoreToken !== undefined) {
      retryClone.headers.delete('Authorization');
    }

    return rawFetch(retryClone);
  };

  const client = createApiClient({
    baseUrl,
    credentials,
    fetch: wrappedFetch,
  });

  return {
    client,
    tokenStore,
    refreshSession,
    getAccessToken: () => tokenStore.getTokens()?.accessToken,
  };
}

interface ApiClientContextValue {
  client: ApiClient;
  tokenStore: SessionTokenStore;
  refreshSession: (previousAccessToken?: string) => Promise<boolean>;
}

const ApiClientContext = createContext<ApiClientContextValue | null>(null);

export interface ApiClientProviderProps {
  /** Provide a pre-built typed client (for tests or shared instances). */
  client?: ApiClient;
  /** Optional configuration when constructing the managed refresh client. */
  options?: HugoApiClientOptions;
  /** Optional pre-built bundle from `createHugoApiClient`. */
  bundle?: HugoApiClientBundle;
  children: ReactNode;
}

export function ApiClientProvider({
  client: externalClient,
  options,
  bundle: externalBundle,
  children,
}: ApiClientProviderProps) {
  const onAuthFailureRef = useRef(options?.onAuthFailure);
  const onSessionRefreshedRef = useRef(options?.onSessionRefreshed);
  useEffect(() => {
    onAuthFailureRef.current = options?.onAuthFailure;
    onSessionRefreshedRef.current = options?.onSessionRefreshed;
  }, [options?.onAuthFailure, options?.onSessionRefreshed]);

  const baseUrl = options?.baseUrl;
  const customFetch = options?.fetch;
  const credentials = options?.credentials;
  const tokenStore = options?.tokenStore;
  const allowCookieRefresh = options?.allowCookieRefresh;

  const value = useMemo<ApiClientContextValue>(() => {
    if (externalBundle) {
      return {
        client: externalBundle.client,
        tokenStore: externalBundle.tokenStore,
        refreshSession: externalBundle.refreshSession,
      };
    }

    if (externalClient) {
      const store = tokenStore ?? createMemoryTokenStore();
      const allowCookie = allowCookieRefresh ?? true;
      let inFlight: Promise<boolean> | null = null;
      return {
        client: externalClient,
        tokenStore: store,
        refreshSession: async (previousAccessToken?: string) => {
          const existing = store.getTokens();
          if (
            previousAccessToken !== undefined &&
            existing?.accessToken &&
            existing.accessToken !== previousAccessToken
          ) {
            return true;
          }
          if (inFlight !== null) {
            return inFlight;
          }
          const refreshToken = existing?.refreshToken;
          if (!refreshToken && !allowCookie) {
            store.setTokens(null);
            onAuthFailureRef.current?.();
            return false;
          }
          const body: Record<string, unknown> = refreshToken
            ? { refresh_token: refreshToken }
            : {};
          inFlight = (async () => {
            try {
              const { data, response } = await externalClient.POST('/api/v1/auth/refresh', {
                params: {
                  header: {
                    'Idempotency-Key': createIdempotencyKey('refresh'),
                  },
                },
                body,
              });
              if (response.status !== 200) {
                store.setTokens(null);
                onAuthFailureRef.current?.();
                return false;
              }
              const rotated = extractSessionTokens(data);
              if (rotated) {
                const merged: SessionTokens = {
                  accessToken: rotated.accessToken ?? existing?.accessToken,
                  refreshToken: rotated.refreshToken ?? existing?.refreshToken,
                  expiresAt: rotated.expiresAt ?? existing?.expiresAt,
                };
                store.setTokens(merged);
                onSessionRefreshedRef.current?.(merged);
              } else {
                onSessionRefreshedRef.current?.(store.getTokens());
              }
              return true;
            } catch {
              store.setTokens(null);
              onAuthFailureRef.current?.();
              return false;
            } finally {
              inFlight = null;
            }
          })();
          return inFlight;
        },
      };
    }

    const built = createHugoApiClient({
      baseUrl,
      fetch: customFetch,
      credentials,
      tokenStore,
      allowCookieRefresh,
      onAuthFailure: () => onAuthFailureRef.current?.(),
      onSessionRefreshed: (tokens) => onSessionRefreshedRef.current?.(tokens),
    });

    return {
      client: built.client,
      tokenStore: built.tokenStore,
      refreshSession: built.refreshSession,
    };
  }, [
    externalBundle,
    externalClient,
    baseUrl,
    customFetch,
    credentials,
    tokenStore,
    allowCookieRefresh,
  ]);

  return createElement(ApiClientContext.Provider, { value }, children);
}

/**
 * Returns the typed `@hugo/api-client-ts` client provided by `ApiClientProvider`.
 */
export function useApiClient(): ApiClient {
  const ctx = useContext(ApiClientContext);
  if (!ctx) {
    throw new Error('useApiClient must be used inside ApiClientProvider');
  }
  return ctx.client;
}

/**
 * Internal helper for components that accept an optional explicit `client` prop
 * while defaulting to the `ApiClientProvider` context.
 */
export function useOptionalApiClient(): ApiClient | null {
  return useContext(ApiClientContext)?.client ?? null;
}

export function useApiRefresh(): (previousAccessToken?: string) => Promise<boolean> {
  const ctx = useContext(ApiClientContext);
  if (!ctx) {
    throw new Error('useApiRefresh must be used inside ApiClientProvider');
  }
  return ctx.refreshSession;
}

export function useSessionTokenStore(): SessionTokenStore {
  const ctx = useContext(ApiClientContext);
  if (!ctx) {
    throw new Error('useSessionTokenStore must be used inside ApiClientProvider');
  }
  return ctx.tokenStore;
}
