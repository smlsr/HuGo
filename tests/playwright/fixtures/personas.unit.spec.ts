import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { test, expect, type Browser, type BrowserContext, type Route } from '@playwright/test';
import {
  attachDevTokenAuthRoute,
  ensurePersonaStorageState,
  getPersona,
  readStoredSessionToken,
  readValidCachedAuthMode,
  storageStatePathFor,
} from './personas.js';

function makeJwt(payload: Record<string, unknown>): string {
  const header = Buffer.from(JSON.stringify({ alg: 'EdDSA', typ: 'JWT' })).toString('base64url');
  const body = Buffer.from(JSON.stringify(payload)).toString('base64url');
  return `${header}.${body}.sig`;
}

async function withEnv(
  overrides: Record<string, string | undefined>,
  fn: () => Promise<void> | void,
): Promise<void> {
  const prev: Record<string, string | undefined> = {};
  for (const [k, v] of Object.entries(overrides)) {
    prev[k] = process.env[k];
    if (v === undefined) {
      delete process.env[k];
    } else {
      process.env[k] = v;
    }
  }
  try {
    await fn();
  } finally {
    for (const [k, v] of Object.entries(prev)) {
      if (v === undefined) {
        delete process.env[k];
      } else {
        process.env[k] = v;
      }
    }
  }
}

test.describe('personas fixture stateless password-login and cache reuse', () => {
  test('password-login strips hugo_refresh, caches stateless JWT at shared statePath, and reuses across calls', async () => {
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'hugo-personas-test-'));
    const baseURL = 'https://hugoai.smldev.net';
    const origin = new URL(baseURL).origin;
    const persona = getPersona('owner@acme.test');
    const expSec = Math.floor(Date.now() / 1000) + 15 * 60;
    const backendJwt = makeJwt({ sub: persona.sub, email: persona.email, exp: expSec });

    let passwordLoginCalls = 0;
    const fakeBrowser = {
      async newContext() {
        return {
          request: {
            async post(url: string) {
              if (url.endsWith('/api/v1/auth/password/login')) {
                passwordLoginCalls += 1;
                return {
                  status: () => 200,
                  headers: () => ({
                    'set-cookie':
                      'hugo_refresh=rt_single_use_secret; Path=/api/v1/auth; HttpOnly; Secure',
                  }),
                  json: async () => ({
                    access_token: backendJwt,
                    account: { id: persona.account },
                    user: { email: persona.email },
                  }),
                  text: async () => JSON.stringify({ access_token: backendJwt }),
                };
              }
              throw new Error(`unexpected POST ${url}`);
            },
          },
          async close() {},
        };
      },
    } as unknown as Browser;

    try {
      await withEnv(
        {
          HUGO_TEST_PASSWORD: 'TestPassword-123!',
          HUGO_BOOTSTRAP_ADMIN_PASSWORD: undefined,
          HUGO_AUTH_MODE: 'dev-token',
        },
        async () => {
          const first = await ensurePersonaStorageState(persona, {
            browser: fakeBrowser,
            baseURL,
            authDir: tmpDir,
            authMode: 'dev-token',
          });
          expect(passwordLoginCalls).toBe(1);
          expect(first.mode).toBe('password-login');
          expect(first.authMode).toBe('password-login');
          expect(first.reused).toBe(false);
          expect(first.storageStatePath).toBe(storageStatePathFor(persona, tmpDir));

          const diskState = JSON.parse(fs.readFileSync(first.storageStatePath, 'utf8')) as {
            cookies: Array<{ name: string }>;
            origins: Array<{
              origin: string;
              localStorage: Array<{ name: string; value: string }>;
            }>;
          };
          expect(diskState.cookies).toEqual([]);
          const ls = diskState.origins.find((o) => o.origin === origin)?.localStorage ?? [];
          expect(ls.find((e) => e.name === 'hugo.auth.access_token')?.value).toBe(backendJwt);
          expect(ls.find((e) => e.name === 'hugo.auth.session')?.value).toBe(backendJwt);
          expect(ls.find((e) => e.name === 'hugo.auth.mode')?.value).toBe('password-login');
          const meta = JSON.parse(ls.find((e) => e.name === 'hugo.auth.persona')?.value || '{}') as {
            exp?: number;
            mode?: string;
          };
          expect(meta.mode).toBe('password-login');
          expect(meta.exp).toBe(expSec);

          // Subsequent calls reuse the cached stateless JWT (zero additional /password/login hits).
          const second = await ensurePersonaStorageState(persona, {
            browser: fakeBrowser,
            baseURL,
            authDir: tmpDir,
            authMode: 'dev-token',
          });
          const third = await ensurePersonaStorageState(persona, {
            browser: fakeBrowser,
            baseURL,
            authDir: tmpDir,
            authMode: 'auto',
          });
          expect(passwordLoginCalls).toBe(1);
          expect(second.mode).toBe('cached');
          expect(second.authMode).toBe('password-login');
          expect(second.reused).toBe(true);
          expect(third.mode).toBe('cached');
          expect(third.authMode).toBe('password-login');
          expect(third.reused).toBe(true);

          // attachDevTokenAuthRoute intercepts /api/* and /api/v1/auth/refresh for password-login.
          let handler: ((route: Route) => Promise<void>) | undefined;
          const fakeCtx = {
            async route(_pattern: string, cb: (route: Route) => Promise<void>) {
              handler = cb;
            },
          } as unknown as BrowserContext;
          const attached = await attachDevTokenAuthRoute(fakeCtx, baseURL, first.storageStatePath);
          expect(attached).toBe(backendJwt);
          expect(handler).toBeDefined();

          let continuedAuthHeader = '';
          await handler!({
            request: () => ({
              url: () => `${baseURL}/api/v1/me`,
              method: () => 'GET',
              headers: () => ({}),
            }),
            continue: async (overrides?: { headers?: Record<string, string> }) => {
              continuedAuthHeader = overrides?.headers?.authorization ?? '';
            },
            fulfill: async () => {
              throw new Error('GET /api/v1/me should continue, not fulfill');
            },
          } as unknown as Route);
          expect(continuedAuthHeader).toBe(`Bearer ${backendJwt}`);

          let refreshStatus = 0;
          let refreshBody = '';
          await handler!({
            request: () => ({
              url: () => `${baseURL}/api/v1/auth/refresh`,
              method: () => 'POST',
              headers: () => ({}),
            }),
            continue: async () => {
              throw new Error('POST /api/v1/auth/refresh should fulfill statelessly');
            },
            fulfill: async (resp: { status?: number; body?: string }) => {
              refreshStatus = resp.status ?? 0;
              refreshBody = resp.body ?? '';
            },
          } as unknown as Route);
          expect(refreshStatus).toBe(200);
          const parsedRefresh = JSON.parse(refreshBody) as { access_token?: string };
          expect(parsedRefresh.access_token).toBe(backendJwt);
        },
      );
    } finally {
      fs.rmSync(tmpDir, { recursive: true, force: true });
    }
  });

  test('readValidCachedAuthMode rejects legacy password-login cache with hugo_refresh or expired JWT', () => {
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'hugo-personas-legacy-'));
    const baseURL = 'https://hugoai.smldev.net';
    const origin = new URL(baseURL).origin;
    const persona = getPersona('owner@acme.test');
    const statePath = storageStatePathFor(persona, tmpDir);
    const validExp = Math.floor(Date.now() / 1000) + 15 * 60;
    const validJwt = makeJwt({ sub: persona.sub, email: persona.email, exp: validExp });
    const expiredJwt = makeJwt({
      sub: persona.sub,
      email: persona.email,
      exp: Math.floor(Date.now() / 1000) + 10,
    });

    try {
      // Legacy state carrying a hugo_refresh cookie must be invalidated.
      fs.writeFileSync(
        statePath,
        JSON.stringify({
          cookies: [
            {
              name: 'hugo_refresh',
              value: 'rt_spent',
              domain: 'hugoai.smldev.net',
              path: '/api/v1/auth',
              expires: validExp,
            },
          ],
          origins: [
            {
              origin,
              localStorage: [
                { name: 'hugo.auth.access_token', value: validJwt },
                {
                  name: 'hugo.auth.persona',
                  value: JSON.stringify({
                    sub: persona.sub,
                    email: persona.email,
                    exp: validExp,
                    mode: 'password-login',
                  }),
                },
                { name: 'hugo.auth.mode', value: 'password-login' },
              ],
            },
          ],
        }),
      );
      expect(readValidCachedAuthMode(statePath, persona, origin, 'dev-token')).toBeNull();

      // Expired JWT must be invalidated by both readValidCachedAuthMode and readStoredSessionToken.
      fs.writeFileSync(
        statePath,
        JSON.stringify({
          cookies: [],
          origins: [
            {
              origin,
              localStorage: [
                { name: 'hugo.auth.access_token', value: expiredJwt },
                {
                  name: 'hugo.auth.persona',
                  value: JSON.stringify({
                    sub: persona.sub,
                    email: persona.email,
                    exp: validExp,
                    mode: 'password-login',
                  }),
                },
                { name: 'hugo.auth.mode', value: 'password-login' },
              ],
            },
          ],
        }),
      );
      expect(readValidCachedAuthMode(statePath, persona, origin, 'dev-token')).toBeNull();
      expect(readStoredSessionToken(statePath, baseURL)).toBeNull();
    } finally {
      fs.rmSync(tmpDir, { recursive: true, force: true });
    }
  });

  test('cached oidc-sso and dev-token storageStates are reused even when HUGO_TEST_PASSWORD is set', async () => {
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'hugo-personas-cache-'));
    const baseURL = 'https://hugoai.smldev.net';
    const origin = new URL(baseURL).origin;
    const persona = getPersona('viewer@acme.test');
    const statePath = storageStatePathFor(persona, tmpDir);
    const expSec = Math.floor(Date.now() / 1000) + 15 * 60;
    const devJwt = makeJwt({ sub: persona.sub, email: persona.email, exp: expSec });

    const failBrowser = {
      async newContext() {
        throw new Error('should not open browser context on valid cache hit');
      },
    } as unknown as Browser;

    try {
      await withEnv({ HUGO_TEST_PASSWORD: 'TestPassword-123!' }, async () => {
        // Case 1: cached oidc-sso hit under authMode='auto'.
        fs.writeFileSync(
          statePath,
          JSON.stringify({
            cookies: [],
            origins: [
              {
                origin,
                localStorage: [
                  {
                    name: 'hugo.auth.persona',
                    value: JSON.stringify({
                      sub: persona.sub,
                      email: persona.email,
                      exp: expSec,
                      mode: 'oidc-sso',
                    }),
                  },
                  { name: 'hugo.auth.mode', value: 'oidc-sso' },
                ],
              },
            ],
          }),
        );
        const ssoHit = await ensurePersonaStorageState(persona, {
          browser: failBrowser,
          baseURL,
          authDir: tmpDir,
          authMode: 'auto',
        });
        expect(ssoHit.mode).toBe('cached');
        expect(ssoHit.authMode).toBe('oidc-sso');
        expect(ssoHit.reused).toBe(true);

        // Case 2: cached dev-token hit under both authMode='auto' and authMode='dev-token'.
        fs.writeFileSync(
          statePath,
          JSON.stringify({
            cookies: [],
            origins: [
              {
                origin,
                localStorage: [
                  { name: 'hugo.auth.access_token', value: devJwt },
                  { name: 'hugo.auth.session', value: devJwt },
                  {
                    name: 'hugo.auth.persona',
                    value: JSON.stringify({
                      sub: persona.sub,
                      email: persona.email,
                      exp: expSec,
                      mode: 'dev-token',
                    }),
                  },
                  { name: 'hugo.auth.mode', value: 'dev-token' },
                ],
              },
            ],
          }),
        );
        const devAutoHit = await ensurePersonaStorageState(persona, {
          browser: failBrowser,
          baseURL,
          authDir: tmpDir,
          authMode: 'auto',
        });
        const devExplicitHit = await ensurePersonaStorageState(persona, {
          browser: failBrowser,
          baseURL,
          authDir: tmpDir,
          authMode: 'dev-token',
        });
        expect(devAutoHit.mode).toBe('cached');
        expect(devAutoHit.authMode).toBe('dev-token');
        expect(devAutoHit.reused).toBe(true);
        expect(devExplicitHit.mode).toBe('cached');
        expect(devExplicitHit.authMode).toBe('dev-token');
        expect(devExplicitHit.reused).toBe(true);
      });
    } finally {
      fs.rmSync(tmpDir, { recursive: true, force: true });
    }
  });
});
