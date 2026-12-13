// Change-Request: CR-021
import {
  annotateCase,
  expect,
  readStoredSessionToken,
  test,
} from '../fixtures/personas.js';
import { resolveBaseURL, shouldIgnoreHTTPSErrors } from '../playwright.config.js';

const FIVE_PART_VERSION_RE = /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-zA-Z._-]+$/;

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

  test('CR-021 AC2: S01 /login renders ui-version footer, login-sso, and Google OIDC /api/v1/auth/sso/start?idp=google redirect', async ({
    browser,
    playwright,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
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
      const navResp = await page.goto(`${targetBaseURL}/login`, {
        waitUntil: 'domcontentloaded',
      });
      expect(navResp?.status() ?? 0).toBe(200);
      await expect(page.getByTestId('screen-login')).toBeVisible();
      await expect(page.getByTestId('ui-version')).toBeVisible();
      await expect(page.getByTestId('login-sso')).toBeVisible();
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
      const startUrl = new URL(`${targetBaseURL}/api/v1/auth/sso/start`);
      startUrl.searchParams.set('idp', 'google');
      startUrl.searchParams.set('return_to', `${targetBaseURL}/`);
      const ssoResp = await api.get(startUrl.toString(), { maxRedirects: 0 });
      expect(ssoResp.headers()['x-hugo-version']).toMatch(FIVE_PART_VERSION_RE);
      expect([302, 303]).toContain(ssoResp.status());
      const location = ssoResp.headers()['location'] || '';
      expect(location).toMatch(/^https?:\/\//);
      const parsedLoc = new URL(location);
      expect(parsedLoc.searchParams.get('response_type')).toBe('code');
      expect(parsedLoc.searchParams.get('state')).toBeTruthy();
      expect(parsedLoc.searchParams.get('code_challenge_method')).toBe('S256');
      if (!targetBaseURL.includes('localtest.me')) {
        expect(parsedLoc.hostname).toMatch(/(^|\.)google\.com$/);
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

      const stored = readStoredSessionToken(personaStorageState, targetBaseURL);
      const meHeaders = stored?.token
        ? { Authorization: `Bearer ${stored.token}` }
        : undefined;
      const meResp = await page.request.get(`${targetBaseURL}/api/v1/me`, {
        headers: meHeaders,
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
});
