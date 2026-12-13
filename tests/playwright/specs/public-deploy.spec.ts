// Change-Request: CR-021
import type { Page } from '@playwright/test';
import {
  annotateCase,
  expect,
  readStoredSessionToken,
  test,
} from '../fixtures/personas.js';
import { resolveBaseURL, shouldIgnoreHTTPSErrors } from '../playwright.config.js';

const FIVE_PART_VERSION_RE = /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-zA-Z._-]+$/;

/**
 * Navigates to `/login` and waits until `GET /api/v1/auth/providers` has
 * settled, loading skeletons have disappeared, and at least one settled login
 * control or empty state has rendered before any negative assertions run.
 */
async function waitForLoginPageSettled(
  page: Page,
  targetBaseURL: string,
): Promise<void> {
  const providersRespPromise = page.waitForResponse(
    (resp) =>
      resp.url().includes('/api/v1/auth/providers') &&
      resp.request().method() === 'GET',
    { timeout: 15_000 },
  );

  const navResp = await page.goto(`${targetBaseURL}/login`, {
    waitUntil: 'domcontentloaded',
  });
  expect(navResp?.status() ?? 0).toBe(200);
  const loginRoot = page.getByTestId('screen-login');
  await expect(loginRoot).toBeVisible();
  await expect(page.getByTestId('ui-version')).toBeVisible();
  const providersResp = await providersRespPromise;
  expect(providersResp.status()).toBe(200);
  // Wait for the response body to finish and React to commit the rendered provider buttons
  // before any negative `toHaveCount(0)` assertions run.
  await providersResp.text();
  await page.evaluate(
    () =>
      new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      ),
  );

  await expect(
    loginRoot.locator('[data-state="loading"], [aria-busy="true"]'),
  ).toHaveCount(0);
  const settledControl = loginRoot
    .getByTestId('login-google')
    .or(loginRoot.getByTestId('login-password-submit'))
    .or(loginRoot.getByTestId('login-identifier-input'))
    .or(loginRoot.getByTestId('login-email'))
    .or(loginRoot.getByTestId('login-sso'))
    .or(loginRoot.locator('[data-state="empty"]'));
  await expect(settledControl.first()).toBeVisible();
}

/**
 * Resolves a bearer access token for direct `page.request` calls.
 * In `dev-token` and stateless `password-login` modes, reads the stored JWT
 * directly from persona storage state. In cookie-backed `oidc-sso` mode,
 * exchanges the active HttpOnly `hugo_refresh` cookie via
 * `POST /api/v1/auth/refresh` (with valid `Origin`) so `page.request` keeps
 * the rotated refresh cookie in its jar.
 */
async function resolveAccessToken(
  page: Page,
  storageStatePath: string,
  targetBaseURL: string,
): Promise<string> {
  const stored = readStoredSessionToken(storageStatePath, targetBaseURL);
  if (stored?.token) {
    return stored.token;
  }
  const origin = new URL(targetBaseURL).origin;
  const refreshResp = await page.request.post(`${targetBaseURL}/api/v1/auth/refresh`, {
    headers: {
      Origin: origin,
      'Content-Type': 'application/json',
    },
    data: {},
  });
  expect(refreshResp.status()).toBe(200);
  const refreshBody = (await refreshResp.json()) as {
    access_token?: string;
    accessToken?: string;
    token?: string;
  };
  const accessToken =
    refreshBody.access_token || refreshBody.accessToken || refreshBody.token || '';
  expect(accessToken).toBeTruthy();
  return accessToken;
}

test.describe('CR-021: Public cloud dev deployment and live verification', () => {
  test('CR-021 AC1: public HTTPS TLS, /healthz, /api/v1/healthz, /api/v1/public/platform-status, and stamped X-Hugo-Version', async ({
    playwright,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const expectedVersion = process.env.EXPECTED_VERSION?.trim() || '';
    annotateCase(testInfo, {
      caseId: 'cr-021-ac1-public-tls-health-headers',
      persona: 'anonymous',
      url: `${targetBaseURL}/healthz`,
      area: 'infra',
    });

    const api = await playwright.request.newContext({
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
    });

    try {
      const webHealth = await api.get(`${targetBaseURL}/healthz`);
      expect(webHealth.status()).toBe(200);
      const webVersion = webHealth.headers()['x-hugo-version'] || '';
      const webCommit = webHealth.headers()['x-hugo-commit'] || '';
      const webCache = webHealth.headers()['cache-control'] || '';
      expect(webVersion).toMatch(FIVE_PART_VERSION_RE);
      expect(webCommit.length).toBeGreaterThanOrEqual(7);
      expect(webCache.toLowerCase()).toContain('no-store');
      if (expectedVersion) {
        expect(webVersion).toBe(expectedVersion);
      }
      const webBody = (await webHealth.json()) as { service?: string; status?: string };
      expect(webBody.service).toBe('hugo-web');
      expect(webBody.status).toBe('ok');

      const apiHealth = await api.get(`${targetBaseURL}/api/v1/healthz?all=true`);
      expect(apiHealth.status()).toBe(200);
      const apiVersion = apiHealth.headers()['x-hugo-version'] || '';
      const apiCommit = apiHealth.headers()['x-hugo-commit'] || '';
      expect(apiVersion).toMatch(FIVE_PART_VERSION_RE);
      expect(apiCommit.length).toBeGreaterThanOrEqual(7);
      expect(apiVersion).toBe(webVersion);

      const platformStatus = await api.get(`${targetBaseURL}/api/v1/public/platform-status`);
      expect(platformStatus.status()).toBe(200);
      expect(platformStatus.headers()['x-hugo-version']).toBe(webVersion);
      const statusBody = (await platformStatus.json()) as { schemaVersion?: number };
      expect(statusBody.schemaVersion).toBe(1);

      const rootResp = await api.get(`${targetBaseURL}/`);
      expect(rootResp.status()).toBe(200);
      expect(rootResp.headers()['x-hugo-version']).toBe(webVersion);
      const rootHtml = await rootResp.text();
      expect(rootHtml).toContain('ui-version');
    } finally {
      await api.dispose();
    }
  });

  test('CR-021 AC2: S01 /login renders clean auth options (zero Fake IdP on cloud) and Google OIDC /api/v1/auth/sso/start?idp=google redirect', async ({
    browser,
    playwright,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const isLocalTarget = targetBaseURL.includes('localtest.me');
    const configuredGoogleClientID =
      process.env.HUGO_GOOGLE_OIDC_CLIENT_ID?.trim() || '';
    const expectGoogleOIDC =
      isLocalTarget ||
      (configuredGoogleClientID.length > 0 &&
        configuredGoogleClientID !== 'hugo-web-google');

    annotateCase(testInfo, {
      caseId: 'cr-021-ac2-login-and-google-oidc',
      persona: 'anonymous',
      url: `${targetBaseURL}/login`,
      area: 'web',
    });

    const context = await browser.newContext({
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
    });
    const page = await context.newPage();
    const pageErrors: string[] = [];
    page.on('pageerror', (err) => pageErrors.push(err.message));

    try {
      await waitForLoginPageSettled(page, targetBaseURL);

      if (!isLocalTarget) {
        await expect(page.getByTestId('login-fake')).toHaveCount(0);
        await expect(page.getByRole('button', { name: /fake/i })).toHaveCount(0);
        await expect(page.getByRole('link', { name: /fake/i })).toHaveCount(0);
        await expect(
          page.locator('a[href*="hugo-web-google"]'),
        ).toHaveCount(0);
      }

      if (expectGoogleOIDC) {
        await expect(page.getByTestId('login-google')).toBeVisible();
      } else {
        await expect(page.getByTestId('login-google')).toHaveCount(0);
        await expect(
          page.getByRole('button', { name: /continue with google/i }),
        ).toHaveCount(0);
      }

      expect(pageErrors).toEqual([]);
    } finally {
      const shotPath = testInfo.outputPath('s01-login.png');
      if (!page.isClosed()) {
        await page.screenshot({ path: shotPath, fullPage: true }).catch(() => {});
        await testInfo.attach('s01-login', {
          path: shotPath,
          contentType: 'image/png',
        });
      }
      await context.close();
    }

    const api = await playwright.request.newContext({
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
    });
    try {
      if (!isLocalTarget) {
        const providersResp = await api.get(`${targetBaseURL}/api/v1/auth/providers`);
        if (providersResp.status() === 200) {
          const body = (await providersResp.json()) as {
            items?: Array<{ idp?: string; client_id?: string }>;
            providers?: Array<{ idp?: string; client_id?: string }>;
          };
          const list = body.items ?? body.providers ?? [];
          for (const p of list) {
            expect((p.idp || '').toLowerCase()).not.toBe('fake');
            expect(p.client_id || '').not.toBe('hugo-web-google');
          }
        }
      }

      const startUrl = new URL(`${targetBaseURL}/api/v1/auth/sso/start`);
      startUrl.searchParams.set('idp', 'google');
      startUrl.searchParams.set('return_to', `${targetBaseURL}/`);
      const ssoResp = await api.get(startUrl.toString(), { maxRedirects: 0 });
      expect(ssoResp.headers()['x-hugo-version']).toMatch(FIVE_PART_VERSION_RE);

      if (expectGoogleOIDC) {
        expect([302, 303]).toContain(ssoResp.status());
        const location = ssoResp.headers()['location'] || '';
        expect(location).toMatch(/^https?:\/\//);
        const parsedLoc = new URL(location);
        expect(parsedLoc.searchParams.get('response_type')).toBe('code');
        expect(parsedLoc.searchParams.get('state')).toBeTruthy();
        expect(parsedLoc.searchParams.get('code_challenge_method')).toBe('S256');
        if (!isLocalTarget) {
          expect(parsedLoc.hostname).toBe('accounts.google.com');
          expect(parsedLoc.pathname).toBe('/o/oauth2/v2/auth');
          expect(parsedLoc.searchParams.get('client_id')).toBe(
            configuredGoogleClientID,
          );
          expect(parsedLoc.searchParams.get('redirect_uri')).toBe(
            `${targetBaseURL}/api/v1/auth/sso/callback`,
          );
        }
      } else {
        const location = ssoResp.headers()['location'] || '';
        expect(location).not.toContain('hugo-web-google');
        expect([302, 303]).not.toContain(ssoResp.status());
      }
    } finally {
      await api.dispose();
    }
  });

  test.describe('authenticated owner@acme.test web journey', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('CR-021 AC3: owner@acme.test verifies /api/v1/me, S21 /health fleet cards, and authenticated app shell /', async ({
      personaPage: page,
      personaStorageState,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      annotateCase(testInfo, {
        caseId: 'cr-021-ac3-owner-authenticated-journey',
        persona: 'owner@acme.test',
        url: `${targetBaseURL}/health`,
        area: 'web',
      });

      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      const accessToken = await resolveAccessToken(
        page,
        personaStorageState,
        targetBaseURL,
      );
      const meResp = await page.request.get(`${targetBaseURL}/api/v1/me`, {
        headers: { Authorization: `Bearer ${accessToken}` },
      });
      expect(meResp.status()).toBe(200);
      const me = (await meResp.json()) as { email?: string };
      expect(me.email?.toLowerCase()).toBe('owner@acme.test');

      const healthNav = await page.goto(`${targetBaseURL}/health`, {
        waitUntil: 'domcontentloaded',
      });
      expect(healthNav?.status() ?? 0).toBeLessThan(400);
      await expect(page.getByTestId('system-health-page')).toBeVisible();
      await expect(page.getByTestId('health-card-ui')).toBeVisible();
      await expect(page.getByTestId('health-card-fleet')).toBeVisible();
      await expect(page.getByTestId('ui-version')).toBeVisible();

      const homeNav = await page.goto(`${targetBaseURL}/`, {
        waitUntil: 'domcontentloaded',
      });
      expect(homeNav?.status() ?? 0).toBeLessThan(400);
      await expect(page.getByTestId('screen-roster')).toBeVisible();
      await expect(page.getByTestId('ui-version')).toBeVisible();
      await expect(page.getByTestId('screen-login')).toHaveCount(0);

      expect(pageErrors).toEqual([]);
    });
  });

  test.describe('authenticated viewer@acme.test RBAC boundary', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('CR-021 AC4: viewer@acme.test sees /health without operator controls and is forbidden on /admin/system/health', async ({
      personaPage: page,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      annotateCase(testInfo, {
        caseId: 'cr-021-ac4-viewer-rbac-boundary',
        persona: 'viewer@acme.test',
        url: `${targetBaseURL}/admin/system/health`,
        area: 'web',
      });

      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      await page.goto(`${targetBaseURL}/health`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('system-health-page')).toBeVisible();
      await expect(page.getByTestId('health-open-operator')).toHaveCount(0);

      await page.goto(`${targetBaseURL}/admin/system/health`, {
        waitUntil: 'domcontentloaded',
      });
      await expect(page.getByTestId('system-health-page')).toBeVisible();
      await expect(page.getByTestId('shell-forbidden')).toBeVisible();

      expect(pageErrors).toEqual([]);
    });
  });

  test('CR-021 AC5: bootstrap admin signs in on /login via username/password and reaches authenticated WebAppShell', async ({
    browser,
    baseURL,
  }, testInfo) => {
    const adminPassword = process.env.HUGO_BOOTSTRAP_ADMIN_PASSWORD?.trim() || '';
    test.skip(
      !adminPassword,
      'HUGO_BOOTSTRAP_ADMIN_PASSWORD not configured; skipping password-auth verification',
    );

    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const isLocalTarget = targetBaseURL.includes('localtest.me');
    const adminIdentifier =
      process.env.HUGO_BOOTSTRAP_ADMIN_IDENTIFIER?.trim() || 'admin';

    annotateCase(testInfo, {
      caseId: 'cr-021-ac5-bootstrap-admin-password-login',
      persona: adminIdentifier,
      url: `${targetBaseURL}/login`,
      area: 'web',
    });

    const context = await browser.newContext({
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
    });
    const page = await context.newPage();
    const pageErrors: string[] = [];
    const consoleErrors: string[] = [];
    let postLogin = false;
    page.on('pageerror', (err) => pageErrors.push(err.message));
    page.on('console', (msg) => {
      if (msg.type() !== 'error') {
        return;
      }
      const text = msg.text();
      const locUrl = msg.location()?.url || '';
      if (
        !postLogin &&
        /status of 401\b/i.test(text) &&
        (locUrl === '' ||
          locUrl.includes('/api/v1/me') ||
          locUrl.includes('/api/v1/auth/refresh'))
      ) {
        return;
      }
      // Browser WebSocket cannot attach Authorization: Bearer headers (G-077);
      // S02 Roster falls back cleanly to 15s REST polling on /api/v1/events 401.
      if (
        /WebSocket connection to '[^']*\/api\/v1\/events[^']*' failed/i.test(text) &&
        /(HTTP Authentication failed|Unexpected response code: 401)/i.test(text)
      ) {
        return;
      }
      consoleErrors.push(text);
    });

    try {
      await waitForLoginPageSettled(page, targetBaseURL);

      if (!isLocalTarget) {
        await expect(page.getByTestId('login-fake')).toHaveCount(0);
        await expect(page.getByRole('button', { name: /fake/i })).toHaveCount(0);
        await expect(page.getByRole('link', { name: /fake/i })).toHaveCount(0);
        await expect(
          page.locator('a[href*="hugo-web-google"]'),
        ).toHaveCount(0);
      }

      const idInput = page.getByTestId('login-identifier-input');
      const pwInput = page.getByTestId('login-password-input');
      const submitBtn = page.getByTestId('login-password-submit');
      await expect(idInput).toBeVisible();
      await expect(pwInput).toBeVisible();
      await expect(submitBtn).toBeVisible();

      await idInput.fill(adminIdentifier);
      await pwInput.fill(adminPassword);

      const [loginResp] = await Promise.all([
        page.waitForResponse(
          (resp) =>
            resp.url().includes('/api/v1/auth/password/login') &&
            resp.request().method() === 'POST',
        ),
        submitBtn.click(),
      ]);
      expect(loginResp.status()).toBe(200);
      postLogin = true;

      await expect(page.getByTestId('screen-login')).toHaveCount(0);
      await expect(page.getByTestId('shell-header')).toBeVisible();
      await expect(page.getByTestId('shell-nav')).toBeVisible();
      await expect(page.getByTestId('shell-main')).toBeVisible();
      await expect(page.getByTestId('ui-version')).toBeVisible();

      const loginJson = (await loginResp.json().catch(() => null)) as {
        access_token?: string;
        accessToken?: string;
        token?: string;
      } | null;
      let loginToken =
        loginJson?.access_token || loginJson?.accessToken || loginJson?.token || '';
      if (!loginToken) {
        const refreshResp = await page.request.post(
          `${targetBaseURL}/api/v1/auth/refresh`,
          {
            headers: {
              Origin: new URL(targetBaseURL).origin,
              'Content-Type': 'application/json',
            },
            data: {},
          },
        );
        expect(refreshResp.status()).toBe(200);
        const refreshJson = (await refreshResp.json()) as {
          access_token?: string;
          accessToken?: string;
          token?: string;
        };
        loginToken =
          refreshJson.access_token || refreshJson.accessToken || refreshJson.token || '';
      }
      expect(loginToken).toBeTruthy();
      const meResp = await page.request.get(`${targetBaseURL}/api/v1/me`, {
        headers: { Authorization: `Bearer ${loginToken}` },
      });
      expect(meResp.status()).toBe(200);

      expect(pageErrors).toEqual([]);
      expect(consoleErrors).toEqual([]);
    } finally {
      const shotPath = testInfo.outputPath('s01-admin-password-shell.png');
      if (!page.isClosed()) {
        await page.screenshot({ path: shotPath, fullPage: true }).catch(() => {});
        await testInfo.attach('s01-admin-password-shell', {
          path: shotPath,
          contentType: 'image/png',
        });
      }
      await context.close();
    }
  });
});
