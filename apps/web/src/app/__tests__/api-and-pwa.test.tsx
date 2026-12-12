import { readdirSync, readFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createMemoryHistory } from '@tanstack/react-router';
import { QueryClient } from '@tanstack/react-query';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  ApiClientProvider,
  WEB_SCREEN_ROUTES,
  WebAppShell,
  buildServiceWorkerScript,
  createHugoApiClient,
  createIdempotencyKey,
  createMemoryTokenStore,
  createWebManifest,
  getShellCacheName,
  initPwa,
  installManifestLink,
  registerServiceWorker,
  registerWebPush,
  shouldCacheShellRequest,
  unregisterWebPush,
  urlBase64ToUint8Array,
  useApiClient,
} from '../index';

const APP_DIR = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const REPO_ROOT = resolve(APP_DIR, '../../../..');

const STUB_BUILD_INFO = {
  version: '0.1.0.184.9d6463c87',
  baseVersion: '0.1.0',
  build: '184',
  commit: '9d6463c87ba2689428e5228e939e458c44136826',
  shortHash: '9d6463c87',
  buildDate: '2026-10-27T14:00:00Z',
};

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('UIF-WEB-SHELL API client context with single-flight refresh', () => {
  it('injects bearer token on same-origin calls, deduplicates concurrent 401 refresh, preserves POST body, and clears auth on refresh failure', async () => {
    const tokenStore = createMemoryTokenStore({
      accessToken: 'expired_access_tok',
      refreshToken: 'refresh_tok_1',
    });

    let refreshCount = 0;
    const seenAuthHeaders: Array<{ path: string; auth: string | null; body?: string }> = [];

    const mockFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      const auth = input.headers.get('Authorization');

      if (url.pathname === '/api/v1/auth/refresh') {
        refreshCount += 1;
        expect(input.headers.get('Idempotency-Key')).toMatch(/^refresh-/);
        const body = (await input.json()) as { refresh_token?: string };
        expect(body.refresh_token).toBe('refresh_tok_1');
        // Delay slightly so both concurrent 401s coalesce onto one refresh call.
        await new Promise((r) => setTimeout(r, 15));
        return new Response(
          JSON.stringify({
            access_token: 'fresh_access_tok',
            refresh_token: 'refresh_tok_2',
            expires_in: 900,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }

      const rawBody = input.method === 'POST' ? await input.text() : undefined;
      seenAuthHeaders.push({ path: url.pathname, auth, body: rawBody });

      if (auth === 'Bearer expired_access_tok') {
        return new Response(JSON.stringify({ code: 'invalid_credentials' }), {
          status: 401,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      return new Response(JSON.stringify({ ok: true, id: 'bot_1' }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    const onSessionRefreshed = vi.fn();
    const onAuthFailure = vi.fn();

    const { client } = createHugoApiClient({
      fetch: mockFetch,
      tokenStore,
      onSessionRefreshed,
      onAuthFailure,
    });

    // Fire two concurrent requests (one GET, one POST with JSON body) that both hit 401.
    const [meRes, createRes] = await Promise.all([
      client.GET('/api/v1/me'),
      client.POST('/api/v1/bots', {
        body: { name: 'Atlas' },
      }),
    ]);

    expect(meRes.response.status).toBe(200);
    expect(createRes.response.status).toBe(200);
    expect(refreshCount).toBe(1);
    expect(onSessionRefreshed).toHaveBeenCalledTimes(1);
    expect(onAuthFailure).not.toHaveBeenCalled();
    expect(tokenStore.getTokens()?.accessToken).toBe('fresh_access_tok');
    expect(tokenStore.getTokens()?.refreshToken).toBe('refresh_tok_2');

    // Retried POST preserved its JSON payload with the rotated bearer token.
    const retriedPost = seenAuthHeaders.find(
      (entry) => entry.path === '/api/v1/bots' && entry.auth === 'Bearer fresh_access_tok',
    );
    expect(retriedPost?.body).toBe(JSON.stringify({ name: 'Atlas' }));

    // Caller-supplied Authorization header is never overwritten and never triggers refresh.
    const customAuthRes = await client.GET('/api/v1/me', {
      headers: { Authorization: 'Bearer hugo_sk_custom' },
    });
    expect(customAuthRes.response.status).toBe(200);
    expect(seenAuthHeaders.some((e) => e.auth === 'Bearer hugo_sk_custom')).toBe(true);
    expect(refreshCount).toBe(1);

    // Refresh failure clears session and triggers onAuthFailure, redirecting WebAppShell to /login.
    const failingStore = createMemoryTokenStore({
      accessToken: 'dead_tok',
      refreshToken: 'dead_refresh',
    });
    let meCalls = 0;
    const failingFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return new Response(
          JSON.stringify({
            status: 'ok',
            service: 'hugo-cloud-api',
            mode: 'live',
            checkedAt: '2026-10-27T15:00:00Z',
            version: STUB_BUILD_INFO.version,
            allUp: true,
            allVersionMatch: true,
            totalServices: 0,
            upServices: 0,
            matchedServices: 0,
            services: [],
            runnerd: [],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/me') {
        meCalls += 1;
        return new Response(JSON.stringify({ code: 'invalid_credentials' }), {
          status: 401,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/auth/refresh') {
        return new Response(JSON.stringify({ code: 'invalid_credentials' }), {
          status: 401,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    const authFailedSpy = vi.fn();
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/approvals'] })}
        queryClient={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
        apiOptions={{
          fetch: failingFetch,
          tokenStore: failingStore,
          onAuthFailure: authFailedSpy,
        }}
      />,
    );

    expect(await screen.findByTestId('screen-login')).toBeInTheDocument();
    await waitFor(() => {
      expect(authFailedSpy).toHaveBeenCalledTimes(1);
    });
    expect(meCalls).toBe(1);
    expect(failingStore.getTokens()).toBeNull();
  });

  it('provides typed client through ApiClientProvider and rejects useApiClient outside provider', () => {
    function Consumer() {
      const api = useApiClient();
      return <span data-testid="has-api">{typeof api.GET}</span>;
    }

    const { unmount } = render(
      <ApiClientProvider options={{ fetch: vi.fn() }}>
        <Consumer />
      </ApiClientProvider>,
    );
    expect(screen.getByTestId('has-api')).toHaveTextContent('function');
    unmount();

    const errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    expect(() => render(<Consumer />)).toThrow(/ApiClientProvider/);
    errSpy.mockRestore();

    expect(createIdempotencyKey('test')).toMatch(/^test-/);
  });
});

describe('UIF-WEB-SHELL PWA manifest, service worker shell cache, and web push', () => {
  it('builds W3C manifest, installs/disposes manifest link, and enforces shell-cache hygiene', () => {
    const manifest = createWebManifest();
    expect(manifest.name).toBe('HUGO');
    expect(manifest.display).toBe('standalone');
    expect(manifest.start_url).toBe('/');
    expect(manifest.icons.length).toBeGreaterThanOrEqual(2);
    expect(manifest.shortcuts.some((s) => s.url === '/approvals')).toBe(true);

    const handle = installManifestLink({ manifest, manifestUrl: '/manifest.webmanifest' });
    expect(handle).not.toBeNull();
    expect(document.head.querySelector('link[rel="manifest"]')?.getAttribute('href')).toBe(
      '/manifest.webmanifest',
    );
    handle?.dispose();
    expect(document.head.querySelector('link[rel="manifest"]')).toBeNull();

    // Cache name derives strictly from buildInfo.version (never hard-coded).
    expect(getShellCacheName(STUB_BUILD_INFO)).toBe(`hugo-shell-${STUB_BUILD_INFO.version}`);

    const origin = 'https://hugo.localtest.me';
    expect(shouldCacheShellRequest('/', 'GET', origin)).toBe(true);
    expect(shouldCacheShellRequest('/index.html', 'GET', origin)).toBe(true);
    expect(shouldCacheShellRequest('/assets/app-abc123.js', 'GET', origin)).toBe(true);
    expect(shouldCacheShellRequest('/manifest.webmanifest', 'GET', origin)).toBe(true);

    // Strictly never caches API, auth, healthz, non-GET, or cross-origin requests.
    expect(shouldCacheShellRequest('/api', 'GET', origin)).toBe(false);
    expect(shouldCacheShellRequest('/api/v1/bots', 'GET', origin)).toBe(false);
    expect(shouldCacheShellRequest('/api/v1/healthz?all=true', 'GET', origin)).toBe(false);
    expect(shouldCacheShellRequest('/healthz', 'GET', origin)).toBe(false);
    expect(shouldCacheShellRequest('/readyz', 'GET', origin)).toBe(false);
    expect(shouldCacheShellRequest('/ws', 'GET', origin)).toBe(false);
    expect(shouldCacheShellRequest('/ws/events', 'GET', origin)).toBe(false);
    expect(shouldCacheShellRequest('/fake/idp/.well-known/openid-configuration', 'GET', origin)).toBe(false);
    expect(shouldCacheShellRequest('/assets/app.js', 'POST', origin)).toBe(false);
    expect(shouldCacheShellRequest('https://evil.example/assets/app.js', 'GET', origin)).toBe(false);
    // Segment-boundary matching must not block legitimate static assets sharing a prefix.
    expect(shouldCacheShellRequest('/api-logo.png', 'GET', origin)).toBe(true);

    const swScript = buildServiceWorkerScript({ buildInfo: STUB_BUILD_INFO });
    expect(swScript).toContain(`hugo-shell-${STUB_BUILD_INFO.version}`);
    expect(swScript).toContain('"/api"');
    expect(swScript).toContain('"/healthz"');
    expect(swScript).toContain('safeInternalPath');
  });

  it('registers service worker, converts VAPID keys, and registers/unregisters web push tokens via typed API', async () => {
    // 1. Service worker registration + update notification + graceful unsupported handling.
    const listeners = new Map<string, Array<() => void>>();
    const installingWorker = {
      state: 'installing',
      addEventListener: (_event: string, cb: () => void) => {
        const list = listeners.get('statechange') ?? [];
        list.push(cb);
        listeners.set('statechange', list);
      },
    };
    const fakeRegistration = {
      installing: installingWorker,
      addEventListener: (event: string, cb: () => void) => {
        const list = listeners.get(event) ?? [];
        list.push(cb);
        listeners.set(event, list);
      },
    } as unknown as ServiceWorkerRegistration;

    const onUpdateAvailable = vi.fn();
    const swRes = await registerServiceWorker({
      scriptUrl: '/sw.js',
      scope: '/',
      onUpdateAvailable,
      serviceWorkerContainer: {
        controller: {} as ServiceWorker,
        register: vi.fn().mockResolvedValue(fakeRegistration),
      },
    });
    expect(swRes.supported).toBe(true);
    expect(swRes.registered).toBe(true);

    // Trigger updatefound -> installed -> notifies onUpdateAvailable.
    listeners.get('updatefound')?.forEach((cb) => cb());
    installingWorker.state = 'installed';
    listeners.get('statechange')?.forEach((cb) => cb());
    expect(onUpdateAvailable).toHaveBeenCalledWith(fakeRegistration);

    const unsupportedSw = await registerServiceWorker({
      serviceWorkerContainer: undefined as unknown as ServiceWorkerContainer,
    });
    expect(unsupportedSw.registered).toBe(false);

    // 2. VAPID base64url conversion + validation.
    const bytes = urlBase64ToUint8Array('SGVsbG8');
    expect(Array.from(bytes)).toEqual([72, 101, 108, 108, 111]);
    expect(() => urlBase64ToUint8Array('')).toThrow(/Invalid VAPID/);
    expect(() => urlBase64ToUint8Array('a')).toThrow(/Invalid VAPID/);
    expect(() => urlBase64ToUint8Array('not valid!')).toThrow(/Invalid VAPID/);

    // 3. Web push registration (denied -> never calls API; granted -> POST /api/v1/push/tokens).
    const postSpy = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/push/tokens' && input.method === 'POST') {
        expect(input.headers.get('Idempotency-Key')).toMatch(/^push-reg-/);
        const body = (await input.json()) as { platform?: string; endpoint?: string };
        expect(body.platform).toBe('web');
        expect(body.endpoint).toBe('https://push.example/sub/1');
        return new Response(
          JSON.stringify({
            id: 'ptok_123',
            user_id: 'usr_owner',
            platform: 'web',
            created_at: '2026-10-27T15:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/push/tokens/ptok_123' && input.method === 'DELETE') {
        expect(input.headers.get('Idempotency-Key')).toMatch(/^push-del-/);
        return new Response(null, { status: 204 });
      }
      return new Response('{}', { status: 404 });
    });

    const { client: pushApi } = createHugoApiClient({ fetch: postSpy });
    const fakeSubscription = {
      endpoint: 'https://push.example/sub/1',
      toJSON: () => ({
        endpoint: 'https://push.example/sub/1',
        keys: { p256dh: 'key_pub', auth: 'key_auth' },
      }),
      unsubscribe: vi.fn().mockResolvedValue(true),
    };
    const fakePushManager = {
      getSubscription: vi.fn().mockResolvedValueOnce(null).mockResolvedValue(fakeSubscription),
      subscribe: vi.fn().mockResolvedValue(fakeSubscription),
    };

    const denied = await registerWebPush({
      api: pushApi,
      vapidPublicKey: 'SGVsbG8',
      registration: { pushManager: fakePushManager },
      notificationApi: {
        permission: 'denied',
        requestPermission: vi.fn().mockResolvedValue('denied'),
      },
    });
    expect(denied).toEqual({ status: 'denied' });
    expect(postSpy).not.toHaveBeenCalled();

    const registered = await registerWebPush({
      api: pushApi,
      vapidPublicKey: 'SGVsbG8',
      registration: { pushManager: fakePushManager },
      notificationApi: {
        permission: 'default',
        requestPermission: vi.fn().mockResolvedValue('granted'),
      },
    });
    expect(registered.status).toBe('registered');
    if (registered.status === 'registered') {
      expect(registered.token.id).toBe('ptok_123');
      expect(registered.token.platform).toBe('web');
    }

    const unregistered = await unregisterWebPush({
      api: pushApi,
      tokenId: 'ptok_123',
      registration: { pushManager: fakePushManager },
    });
    expect(unregistered).toEqual({ unsubscribed: true, deleted: true });

    // initPwa wires manifest + service worker cleanly.
    const initResult = await initPwa({
      manifestUrl: '/manifest.webmanifest',
      serviceWorkerContainer: {
        controller: null,
        register: vi.fn().mockResolvedValue(fakeRegistration),
      },
    });
    expect(initResult.serviceWorker.registered).toBe(true);
    initResult.dispose();
  });
});

describe('UIF-WEB-SHELL AC3 NFR & screen coverage invariants', () => {
  it('AC3: clean checkout satisfies NFR-1 (no vendor telemetry, no role checks, no hard-coded versions, generated API types only) and covers every W screen', () => {
    const sourceFiles = readdirSync(APP_DIR)
      .filter((name) => /\.(?:ts|tsx)$/.test(name))
      .map((name) => ({
        name,
        content: readFileSync(join(APP_DIR, name), 'utf8'),
      }));

    expect(sourceFiles.length).toBeGreaterThanOrEqual(5);

    for (const file of sourceFiles) {
      // No vendor telemetry SDKs.
      expect(file.content).not.toMatch(/dd-trace|datadog|statsd|prom-client|@sentry/i);
      // No hand-written role checks.
      expect(file.content).not.toMatch(/\brole\s*(?:===|!==|==|!=)/);
      expect(file.content).not.toMatch(/\broles\.includes\b/);
      // No hard-coded 5-part version strings.
      expect(file.content).not.toMatch(/\b\d+\.\d+\.\d+\.\d+\.[0-9a-f]{9}\b/);
    }

    // Core API-touching modules import generated types from @hugo/api-client-ts.
    for (const name of ['api.ts', 'auth.tsx', 'VersionFooter.tsx', 'pwa.ts']) {
      const file = sourceFiles.find((f) => f.name === name);
      expect(file, `expected ${name} in apps/web/src/app/`).toBeDefined();
      expect(file!.content).toContain('@hugo/api-client-ts');
    }

    // Every W screen in tests/plan/cases/ui/screens.yaml is registered in WEB_SCREEN_ROUTES.
    const screensYaml = readFileSync(join(REPO_ROOT, 'tests/plan/cases/ui/screens.yaml'), 'utf8');
    const routeMatches = [...screensYaml.matchAll(/^\s+route:\s*(\S+)\s*$/gm)].map((m) => m[1]);
    expect(routeMatches.length).toBeGreaterThanOrEqual(30);

    const registeredPaths = new Set<string>(WEB_SCREEN_ROUTES.map((r) => r.path));
    for (const rawRoute of routeMatches) {
      const tanstackPath = rawRoute.split('#')[0]!.replace(/:([A-Za-z0-9_]+)/g, '$$$1');
      expect(
        registeredPaths.has(tanstackPath),
        `missing W screen route ${rawRoute} (TanStack path ${tanstackPath}) in WEB_SCREEN_ROUTES`,
      ).toBe(true);
    }
  });
});
