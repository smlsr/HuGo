import type { ApiClient, components } from '@hugo/api-client-ts';
import { UI_BUILD_INFO, type UiBuildInfo } from '../lib/buildinfo';
import { createIdempotencyKey } from './api';

export interface WebAppManifestIcon {
  src: string;
  sizes: string;
  type: string;
  purpose?: string;
}

export interface WebAppManifestShortcut {
  name: string;
  short_name?: string;
  description?: string;
  url: string;
}

export interface WebAppManifest {
  id: string;
  name: string;
  short_name: string;
  description: string;
  start_url: string;
  scope: string;
  display: 'standalone' | 'minimal-ui' | 'fullscreen' | 'browser';
  background_color: string;
  theme_color: string;
  icons: WebAppManifestIcon[];
  shortcuts: WebAppManifestShortcut[];
}

export interface CreateWebManifestOptions {
  basePath?: string;
  backgroundColor?: string;
  themeColor?: string;
}

export const DEFAULT_SHELL_CACHE_URLS = [
  '/',
  '/index.html',
  '/manifest.webmanifest',
] as const;

export const SHELL_CACHE_PREFIX = 'hugo-shell-';

const NEVER_CACHE_PATH_PREFIXES = [
  '/api',
  '/healthz',
  '/readyz',
  '/fake',
  '/ws',
  '/_shim',
] as const;

const CACHEABLE_ASSET_EXTENSIONS = [
  '.js',
  '.mjs',
  '.css',
  '.svg',
  '.png',
  '.webp',
  '.ico',
  '.woff',
  '.woff2',
  '.webmanifest',
] as const;

function normalizeBasePath(basePath: string): string {
  const trimmed = basePath.trim();
  if (trimmed === '' || trimmed === '/') {
    return '/';
  }
  const withLead = trimmed.startsWith('/') ? trimmed : `/${trimmed}`;
  return withLead.endsWith('/') ? withLead : `${withLead}/`;
}

/**
 * Generates the W3C Web App Manifest for installing HUGO Web as a standalone PWA.
 */
export function createWebManifest(
  options: CreateWebManifestOptions = {},
): WebAppManifest {
  const scope = normalizeBasePath(options.basePath ?? '/');
  return {
    id: scope,
    name: 'HUGO',
    short_name: 'HUGO',
    description: 'HUGO bot workspace, approvals, companions, and portal',
    start_url: scope,
    scope,
    display: 'standalone',
    background_color: options.backgroundColor ?? '#0f1115',
    theme_color: options.themeColor ?? '#14b8a6',
    icons: [
      {
        src: `${scope}icons/hugo-192.png`,
        sizes: '192x192',
        type: 'image/png',
        purpose: 'any',
      },
      {
        src: `${scope}icons/hugo-512.png`,
        sizes: '512x512',
        type: 'image/png',
        purpose: 'any maskable',
      },
    ],
    shortcuts: [
      {
        name: 'Approvals inbox',
        short_name: 'Approvals',
        description: 'Review pending bot approvals',
        url: `${scope}approvals`,
      },
      {
        name: 'New bot',
        short_name: 'New bot',
        description: 'Create a new HUGO bot',
        url: `${scope}bots/new`,
      },
    ],
  };
}

export interface ManifestLinkHandle {
  href: string;
  manifest: WebAppManifest;
  dispose: () => void;
}

/**
 * Installs or updates `<link rel="manifest">` in the document head.
 * When `manifestUrl` is omitted, creates a Blob URL from `createWebManifest()`
 * and revokes it when `dispose()` is called.
 */
export function installManifestLink(options?: {
  manifest?: WebAppManifest;
  manifestUrl?: string;
  doc?: Document;
}): ManifestLinkHandle | null {
  const doc = options?.doc ?? (typeof document !== 'undefined' ? document : undefined);
  if (!doc || !doc.head) {
    return null;
  }

  const manifest = options?.manifest ?? createWebManifest();
  let href = options?.manifestUrl ?? '';
  let createdBlobUrl: string | null = null;

  if (!href) {
    if (
      typeof Blob !== 'undefined' &&
      typeof URL !== 'undefined' &&
      typeof URL.createObjectURL === 'function'
    ) {
      const blob = new Blob([JSON.stringify(manifest)], {
        type: 'application/manifest+json',
      });
      createdBlobUrl = URL.createObjectURL(blob);
      href = createdBlobUrl;
    } else {
      href = '/manifest.webmanifest';
    }
  }

  let link = doc.head.querySelector<HTMLLinkElement>('link[rel="manifest"]');
  const createdElement = link === null;
  if (!link) {
    link = doc.createElement('link');
    link.rel = 'manifest';
    doc.head.appendChild(link);
  }
  const previousHref = link.getAttribute('href');
  link.href = href;

  return {
    href,
    manifest,
    dispose: () => {
      if (createdBlobUrl && typeof URL !== 'undefined' && typeof URL.revokeObjectURL === 'function') {
        URL.revokeObjectURL(createdBlobUrl);
      }
      if (link) {
        if (createdElement) {
          link.remove();
        } else if (previousHref !== null) {
          link.setAttribute('href', previousHref);
        }
      }
    },
  };
}

/**
 * Derives the shell cache namespace strictly from the build-time stamped version
 * (`UI_BUILD_INFO.version`) — never hard-coded.
 */
export function getShellCacheName(buildInfo: UiBuildInfo = UI_BUILD_INFO): string {
  return `${SHELL_CACHE_PREFIX}${buildInfo.version}`;
}

/**
 * Returns true only for same-origin static GET requests eligible for app-shell caching.
 * Strictly excludes API, auth, healthz (Cache-Control: no-store), and cross-origin URLs.
 */
export function shouldCacheShellRequest(
  rawUrl: string | URL,
  method: string,
  origin: string,
): boolean {
  if (method.toUpperCase() !== 'GET') {
    return false;
  }
  let parsed: URL;
  try {
    parsed = rawUrl instanceof URL ? rawUrl : new URL(rawUrl, origin);
  } catch {
    return false;
  }
  if (parsed.origin !== origin) {
    return false;
  }
  const path = parsed.pathname;
  for (const denied of NEVER_CACHE_PATH_PREFIXES) {
    if (path === denied || path.startsWith(`${denied}/`)) {
      return false;
    }
  }
  if (path === '/' || path === '/index.html' || path.startsWith('/assets/')) {
    return true;
  }
  const lower = path.toLowerCase();
  return CACHEABLE_ASSET_EXTENSIONS.some((ext) => lower.endsWith(ext));
}

/**
 * Generates a self-contained Service Worker script for shell caching and web push
 * notification handling, stamped with the build's 5-part version.
 */
export function buildServiceWorkerScript(options?: {
  buildInfo?: UiBuildInfo;
  shellUrls?: readonly string[];
}): string {
  const cacheName = getShellCacheName(options?.buildInfo ?? UI_BUILD_INFO);
  const shellUrls = options?.shellUrls ?? DEFAULT_SHELL_CACHE_URLS;
  const deniedPrefixes = JSON.stringify(NEVER_CACHE_PATH_PREFIXES);
  const precacheList = JSON.stringify(shellUrls);

  return [
    `const CACHE_NAME = ${JSON.stringify(cacheName)};`,
    `const CACHE_PREFIX = ${JSON.stringify(SHELL_CACHE_PREFIX)};`,
    `const SHELL_URLS = ${precacheList};`,
    `const DENIED_PREFIXES = ${deniedPrefixes};`,
    '',
    'function isDeniedPath(pathname) {',
    '  return DENIED_PREFIXES.some((prefix) => pathname === prefix || pathname.startsWith(prefix + "/"));',
    '}',
    '',
    'self.addEventListener("install", (event) => {',
    '  event.waitUntil(',
    '    caches.open(CACHE_NAME).then((cache) => cache.addAll(SHELL_URLS)).then(() => self.skipWaiting()),',
    '  );',
    '});',
    '',
    'self.addEventListener("activate", (event) => {',
    '  event.waitUntil(',
    '    caches.keys().then((keys) =>',
    '      Promise.all(',
    '        keys.filter((k) => k.startsWith(CACHE_PREFIX) && k !== CACHE_NAME).map((k) => caches.delete(k)),',
    '      ),',
    '    ).then(() => self.clients.claim()),',
    '  );',
    '});',
    '',
    'self.addEventListener("fetch", (event) => {',
    '  const req = event.request;',
    '  if (req.method !== "GET") return;',
    '  const url = new URL(req.url);',
    '  if (url.origin !== self.location.origin || isDeniedPath(url.pathname)) return;',
    '  if (req.mode === "navigate") {',
    '    event.respondWith(',
    '      fetch(req).catch(() => caches.match("/index.html").then((cached) => cached || Response.error())),',
    '    );',
    '    return;',
    '  }',
    '  if (url.pathname.startsWith("/assets/")) {',
    '    event.respondWith(',
    '      caches.match(req).then((cached) => cached || fetch(req).then((res) => {',
    '        if (res.ok) {',
    '          const copy = res.clone();',
    '          caches.open(CACHE_NAME).then((cache) => cache.put(req, copy));',
    '        }',
    '        return res;',
    '      })),',
    '    );',
    '  }',
    '});',
    '',
    'function safeInternalPath(rawUrl) {',
    '  if (typeof rawUrl !== "string") return "/";',
    '  if (!rawUrl.startsWith("/") || rawUrl.startsWith("//") || rawUrl.startsWith("/\\\\") || rawUrl.includes("://")) return "/";',
    '  return rawUrl;',
    '}',
    '',
    'self.addEventListener("push", (event) => {',
    '  let payload = { title: "HUGO", body: "You have a new update.", url: "/" };',
    '  try {',
    '    if (event.data) {',
    '      const parsed = event.data.json();',
    '      if (parsed && typeof parsed === "object") {',
    '        payload = {',
    '          title: typeof parsed.title === "string" && parsed.title ? parsed.title : payload.title,',
    '          body: typeof parsed.body === "string" ? parsed.body : payload.body,',
    '          url: safeInternalPath(parsed.url),',
    '        };',
    '      }',
    '    }',
    '  } catch {',
    '    // Ignore malformed push payloads and fall back to generic notification.',
    '  }',
    '  event.waitUntil(self.registration.showNotification(payload.title, { body: payload.body, data: { url: payload.url } }));',
    '});',
    '',
    'self.addEventListener("notificationclick", (event) => {',
    '  event.notification.close();',
    '  const rawUrl = event.notification && event.notification.data ? event.notification.data.url : "/";',
    '  event.waitUntil(self.clients.openWindow(safeInternalPath(rawUrl)));',
    '});',
    '',
  ].join('\n');
}

export interface RegisterServiceWorkerOptions {
  scriptUrl?: string;
  scope?: string;
  serviceWorkerContainer?: Pick<ServiceWorkerContainer, 'register' | 'controller'>;
  onUpdateAvailable?: (registration: ServiceWorkerRegistration) => void;
}

export interface ServiceWorkerRegistrationResult {
  supported: boolean;
  registered: boolean;
  registration?: ServiceWorkerRegistration;
  error?: string;
}

/**
 * Registers the HUGO shell service worker with graceful fallback when
 * `navigator.serviceWorker` is unsupported or registration fails.
 */
export async function registerServiceWorker(
  options: RegisterServiceWorkerOptions = {},
): Promise<ServiceWorkerRegistrationResult> {
  const container =
    options.serviceWorkerContainer ??
    (typeof navigator !== 'undefined' && 'serviceWorker' in navigator
      ? navigator.serviceWorker
      : undefined);

  if (!container || typeof container.register !== 'function') {
    return { supported: false, registered: false };
  }

  const scriptUrl = options.scriptUrl ?? '/sw.js';
  const scope = options.scope ?? '/';

  try {
    const registration = await container.register(scriptUrl, { scope });
    if (options.onUpdateAvailable && typeof registration.addEventListener === 'function') {
      registration.addEventListener('updatefound', () => {
        const installing = registration.installing;
        if (!installing || typeof installing.addEventListener !== 'function') {
          return;
        }
        installing.addEventListener('statechange', () => {
          if (installing.state === 'installed' && container.controller) {
            options.onUpdateAvailable?.(registration);
          }
        });
      });
    }
    return { supported: true, registered: true, registration };
  } catch (err) {
    return {
      supported: true,
      registered: false,
      error: err instanceof Error ? err.message : 'Service worker registration failed',
    };
  }
}

/**
 * Converts a URL-safe base64 VAPID public key into an ArrayBuffer-backed
 * `Uint8Array` for `PushManager.subscribe({ applicationServerKey })`.
 */
export function urlBase64ToUint8Array(base64Url: string): Uint8Array<ArrayBuffer> {
  const trimmed = base64Url.trim();
  const unpadded = trimmed.replace(/=+$/, '');
  if (!unpadded || unpadded.length % 4 === 1 || !/^[A-Za-z0-9_-]+={0,2}$/.test(trimmed)) {
    throw new Error('Invalid VAPID base64url public key');
  }
  const padding = '='.repeat((4 - (unpadded.length % 4)) % 4);
  const base64 = (unpadded + padding).replace(/-/g, '+').replace(/_/g, '/');
  const raw = atob(base64);
  const buffer = new ArrayBuffer(raw.length);
  const output = new Uint8Array(buffer);
  for (let i = 0; i < raw.length; i += 1) {
    output[i] = raw.charCodeAt(i);
  }
  return output;
}

export interface NotificationPermissionApi {
  readonly permission: NotificationPermission;
  requestPermission(): Promise<NotificationPermission>;
}

export interface PushManagerLike {
  getSubscription(): Promise<PushSubscriptionLike | null>;
  subscribe(options: PushSubscriptionOptionsInit): Promise<PushSubscriptionLike>;
}

export interface PushSubscriptionLike {
  readonly endpoint: string;
  toJSON(): PushSubscriptionJSON;
  unsubscribe(): Promise<boolean>;
}

export interface RegisterWebPushOptions {
  api: ApiClient;
  vapidPublicKey: string;
  registration?: { pushManager?: PushManagerLike };
  notificationApi?: NotificationPermissionApi;
  idempotencyKey?: string;
}

export type WebPushRegistrationResult =
  | { status: 'unsupported' }
  | { status: 'denied' }
  | {
      status: 'registered';
      token: components['schemas']['PushToken'];
      subscription: PushSubscriptionLike;
    }
  | { status: 'error'; message: string };

async function resolvePushManager(
  registration?: { pushManager?: PushManagerLike },
): Promise<PushManagerLike | undefined> {
  if (registration?.pushManager) {
    return registration.pushManager;
  }
  if (
    typeof navigator === 'undefined' ||
    !('serviceWorker' in navigator) ||
    typeof window === 'undefined' ||
    !('PushManager' in window)
  ) {
    return undefined;
  }
  try {
    const existingReg =
      typeof navigator.serviceWorker.getRegistration === 'function'
        ? await navigator.serviceWorker.getRegistration()
        : undefined;
    if (existingReg?.pushManager) {
      return existingReg.pushManager;
    }
    return undefined;
  } catch {
    return undefined;
  }
}

/**
 * Subscribes the browser to Web Push via PushManager and registers the token
 * with `POST /api/v1/push/tokens` using the typed `@hugo/api-client-ts` client.
 * Never logs push subscription endpoints or key material.
 */
export async function registerWebPush(
  options: RegisterWebPushOptions,
): Promise<WebPushRegistrationResult> {
  const notificationApi: NotificationPermissionApi | undefined =
    options.notificationApi ??
    (typeof Notification !== 'undefined' ? Notification : undefined);

  if (!notificationApi) {
    return { status: 'unsupported' };
  }

  const pushManager = await resolvePushManager(options.registration);
  if (!pushManager) {
    return { status: 'unsupported' };
  }

  let permission = notificationApi.permission;
  if (permission === 'default') {
    permission = await notificationApi.requestPermission();
  }
  if (permission !== 'granted') {
    return { status: 'denied' };
  }

  try {
    let subscription = await pushManager.getSubscription();
    if (!subscription) {
      const applicationServerKey = urlBase64ToUint8Array(options.vapidPublicKey);
      subscription = await pushManager.subscribe({
        userVisibleOnly: true,
        applicationServerKey,
      });
    }

    const serialized = subscription.toJSON();
    const { data, response } = await options.api.POST('/api/v1/push/tokens', {
      params: {
        header: {
          'Idempotency-Key': options.idempotencyKey ?? createIdempotencyKey('push-reg'),
        },
      },
      body: {
        platform: 'web',
        endpoint: serialized.endpoint ?? subscription.endpoint,
        keys: serialized.keys ?? {},
      },
    });

    if (response.status !== 200 || !data) {
      return {
        status: 'error',
        message: `Push registration failed (HTTP ${response.status}).`,
      };
    }

    return {
      status: 'registered',
      token: data,
      subscription,
    };
  } catch (err) {
    return {
      status: 'error',
      message: err instanceof Error ? err.message : 'Push registration failed.',
    };
  }
}

export interface UnregisterWebPushOptions {
  api: ApiClient;
  tokenId?: string;
  registration?: { pushManager?: PushManagerLike };
  idempotencyKey?: string;
}

export interface WebPushUnregisterResult {
  unsubscribed: boolean;
  deleted: boolean;
  error?: string;
}

/**
 * Unsubscribes the browser push subscription and revokes the stored token via
 * `DELETE /api/v1/push/tokens/{tokenId}` when `tokenId` is provided.
 */
export async function unregisterWebPush(
  options: UnregisterWebPushOptions,
): Promise<WebPushUnregisterResult> {
  let unsubscribed = false;
  let deleted = false;

  try {
    const pushManager = await resolvePushManager(options.registration);

    if (pushManager) {
      const existing = await pushManager.getSubscription();
      if (existing) {
        unsubscribed = await existing.unsubscribe();
      }
    }

    if (options.tokenId && options.tokenId.trim() !== '') {
      const { response } = await options.api.DELETE('/api/v1/push/tokens/{tokenId}', {
        params: {
          path: { tokenId: options.tokenId },
          header: {
            'Idempotency-Key': options.idempotencyKey ?? createIdempotencyKey('push-del'),
          },
        },
      });
      if (response.status === 204 || response.status === 200 || response.status === 404) {
        deleted = true;
      } else {
        return {
          unsubscribed,
          deleted: false,
          error: `Push token deletion failed (HTTP ${response.status}).`,
        };
      }
    }

    return { unsubscribed, deleted };
  } catch (err) {
    return {
      unsubscribed,
      deleted,
      error: err instanceof Error ? err.message : 'Push unregistration failed.',
    };
  }
}

export interface InitPwaOptions {
  manifest?: WebAppManifest;
  manifestUrl?: string;
  scriptUrl?: string;
  scope?: string;
  doc?: Document;
  serviceWorkerContainer?: Pick<ServiceWorkerContainer, 'register' | 'controller'>;
  onUpdateAvailable?: (registration: ServiceWorkerRegistration) => void;
}

export async function initPwa(options: InitPwaOptions = {}) {
  const manifestHandle = installManifestLink({
    manifest: options.manifest,
    manifestUrl: options.manifestUrl,
    doc: options.doc,
  });
  const swResult = await registerServiceWorker({
    scriptUrl: options.scriptUrl,
    scope: options.scope,
    serviceWorkerContainer: options.serviceWorkerContainer,
    onUpdateAvailable: options.onUpdateAvailable,
  });

  return {
    manifest: manifestHandle,
    serviceWorker: swResult,
    dispose: () => {
      manifestHandle?.dispose();
    },
  };
}
